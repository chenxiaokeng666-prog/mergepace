package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// The admin bypass on Mergepace's own ruleset (trust design, section 5):
// repository admins may merge a pull request without Mergepace's check, so
// nobody is locked out while Mergepace is down. It never covers direct
// pushes: the bypass is limited to merging pull requests.
const (
	adminRoleID      = 5 // GitHub's built-in "Repository admin" role
	adminActorType   = "RepositoryRole"
	adminBypassMode  = "pull_request" // only when merging a pull request
	bypassModeAlways = "always"
)

// Admin bypass states for AdminBypass.
const (
	BypassNone    = "none"    // Mergepace has no ruleset of its own here
	BypassOff     = "off"     // its ruleset lets nobody bypass it
	BypassOn      = "on"      // its ruleset lets someone bypass it
	BypassUnknown = "unknown" // GitHub didn't show who may bypass it
)

// ErrNoOwnRuleset means the repository has no ruleset of Mergepace's own
// (named after its check), so there is nothing Mergepace may add a bypass
// to: the check is required by a rule someone else made, or not at all.
var ErrNoOwnRuleset = errors.New("no ruleset of Mergepace's own")

// ErrBypassMode means GitHub didn't keep the admin bypass to merging pull
// requests (it would have let admins push directly too), so Mergepace put
// the old bypass list back: nothing was changed. When admins could already
// bypass the ruleset for direct pushes, it comes with ErrBypassWasWide.
var ErrBypassMode = errors.New("the code host can't limit the bypass to merging pull requests")

// ErrBypassWasWide comes with ErrBypassMode when the old bypass list,
// put back, already let admins bypass the ruleset for direct pushes too:
// they still can, as before.
var ErrBypassWasWide = errors.New("admins could already bypass the ruleset for direct pushes, and still can")

// bypassUndoTime bounds reading the ruleset back after a change and putting
// the old list back: both run even when the caller's context is done, so
// a request cut short still leaves the ruleset as it was or as asked.
const bypassUndoTime = 10 * time.Second

// ErrBypassStuck means putting the old bypass list back failed, after
// GitHub didn't keep the pull_request mode (it comes with ErrBypassMode
// then) or after the ruleset couldn't be read back: admins may now bypass
// the ruleset for direct pushes as well, until a person removes it.
var ErrBypassStuck = errors.New("the old bypass list couldn't be put back")

// AdminBypass says whether the repository's own ruleset named check lets
// anyone bypass it: BypassOn when it lists any bypass actor, BypassOff
// when it lists none, BypassNone when there is no such ruleset, and
// BypassUnknown when GitHub leaves the list out (it shows it only to those
// who may change the ruleset).
func (c *Client) AdminBypass(ctx context.Context, owner, name, check string) (string, error) {
	st, _, err := c.adminBypass(ctx, owner, name, check)
	return st, err
}

// adminBypass is AdminBypass and the id of the ruleset it read (0 when
// there is none), so the caller needn't list the rulesets again.
func (c *Client) adminBypass(ctx context.Context, owner, name, check string) (string, int64, error) {
	id, err := c.ownRuleset(ctx, owner, name, check)
	if err != nil {
		return "", 0, planErr(err)
	}
	if id == 0 {
		return BypassNone, 0, nil
	}
	var rs struct {
		BypassActors *[]map[string]any `json:"bypass_actors"`
	}
	if err := c.get(ctx, fmt.Sprintf("%s/rulesets/%d", repoPath(owner, name), id), &rs); err != nil {
		return "", 0, planErr(err)
	}
	switch {
	case rs.BypassActors == nil:
		return BypassUnknown, id, nil
	case len(*rs.BypassActors) == 0:
		return BypassOff, id, nil
	}
	return BypassOn, id, nil
}

// BypassFacts is what Setup shows about getting around Mergepace's check:
// State is AdminBypass's answer; OtherRule is true when a rule that isn't
// Mergepace's own (an organization's ruleset, another ruleset, or classic
// branch protection) also requires the check on branch, so admins can't
// merge without it whatever Mergepace's own rule says. It is read only
// when Mergepace has a ruleset of its own with nobody bypassing it, and
// stays false when it couldn't be told (fail toward today's text).
type BypassFacts struct {
	State     string
	OtherRule bool
}

// Bypass reads AdminBypass and, only when nobody may bypass Mergepace's own
// ruleset, whether another rule also requires check on branch: the
// branch's rules (one read, a few pages at most), and only when none of
// them does, classic branch protection (one more read).
func (c *Client) Bypass(ctx context.Context, owner, name, branch, check string) (BypassFacts, error) {
	st, own, err := c.adminBypass(ctx, owner, name, check)
	if err != nil {
		return BypassFacts{}, err
	}
	out := BypassFacts{State: st}
	if st != BypassOff {
		return out, nil
	}
	out.OtherRule = c.otherRuleRequires(ctx, owner, name, branch, check, own)
	return out, nil
}

// otherRuleRequires says whether a rule other than ruleset own requires
// check on branch. A read that fails counts as no: the row then keeps its
// plain text, which promises nothing about other rules.
func (c *Client) otherRuleRequires(ctx context.Context, owner, name, branch, check string, own int64) bool {
	for page := 1; page <= requiredRulePages; page++ {
		var rules []struct {
			Type       string `json:"type"`
			RulesetID  int64  `json:"ruleset_id"`
			SourceType string `json:"ruleset_source_type"`
			Parameters struct {
				Checks []struct {
					Context string `json:"context"`
				} `json:"required_status_checks"`
			} `json:"parameters"`
		}
		if err := c.get(ctx, fmt.Sprintf("%s/rules/branches/%s?per_page=100&page=%d", repoPath(owner, name), url.PathEscape(branch), page), &rules); err != nil {
			return false
		}
		for _, r := range rules {
			if r.Type != "required_status_checks" || (r.RulesetID == own && r.SourceType == "Repository") ||
				(r.RulesetID == 0 && r.SourceType == "") {
				continue // not a check rule, Mergepace's own, or not attributable
			}
			for _, ch := range r.Parameters.Checks {
				if ch.Context == check {
					return true
				}
			}
		}
		if len(rules) < 100 {
			break
		}
	}
	found := false
	err := c.requiredSummaryFor(ctx, owner, name, branch, true, true, func(ctxName string, _ int64) {
		found = found || ctxName == check
	})
	return err == nil && found
}

// AllowAdminBypass lets repository admins merge pull requests without
// check, on the repository's own ruleset of that name: it adds the
// repository admin role as a bypass actor in pull_request mode, keeping
// everything else in the ruleset as it is. An admin role already listed in
// pull_request mode is left alone; one listed in a wider mode is narrowed
// to it (admins then can't push directly any more). It reads the ruleset
// back, also when the change failed in a way GitHub may still have applied
// it: when GitHub didn't keep the pull_request mode, it puts the old list
// back and returns ErrBypassMode, and when the read fails, it puts the old
// list back too (it can't tell what GitHub kept), so the bypass never
// widens to direct pushes. Any error but ErrBypassStuck leaves the ruleset
// as it was, so trying again is safe.
//
// added says the admins' bypass is new: the admin role wasn't listed
// before and GitHub now keeps it to pull requests. It's false when admins
// already could (nothing is written) and when a wider mode was narrowed
// (stricter, not looser), and with any error.
//
// No ruleset of Mergepace's own is ErrNoOwnRuleset; a refusal because of
// the plan is ErrPlan; any other 403 or 404 is a *RulesetRefusedError.
func (c *Client) AllowAdminBypass(ctx context.Context, owner, name, check string) (added bool, err error) {
	id, err := c.ownRuleset(ctx, owner, name, check)
	if err != nil {
		return false, c.bypassErr(check, err)
	}
	if id == 0 {
		return false, ErrNoOwnRuleset
	}
	path := fmt.Sprintf("%s/rulesets/%d", repoPath(owner, name), id)
	var rs map[string]any
	if err := c.get(ctx, path, &rs); err != nil {
		return false, c.bypassErr(check, err)
	}
	old, shown := rs["bypass_actors"].([]any)
	if !shown {
		// GitHub didn't show the list (left out or null): writing one
		// would drop what's there, and null is never sent back.
		return false, &RulesetRefusedError{Ruleset: check, Err: errors.New("bypass list not shown")}
	}
	var actors []any
	switch adminMode(old) {
	case adminBypassMode:
		return false, nil // admins may already bypass it, for pull requests only
	case "":
		actors = append(append([]any{}, old...), map[string]any{
			"actor_id": adminRoleID, "actor_type": adminActorType, "bypass_mode": adminBypassMode,
		})
	default:
		actors = narrowAdmin(old) // listed in a wider mode: keep it to pull requests
	}
	putErr := c.send(ctx, http.MethodPut, path, rulesetBody(rs, actors), nil)
	var ge *Error
	if errors.As(putErr, &ge) && ge.Status < http.StatusInternalServerError {
		return false, c.bypassErr(check, putErr) // refused: GitHub changed nothing
	}
	// Read back what GitHub kept, also after a failed change (a time-out
	// or a server error may still have been applied).
	undo, cancel := context.WithTimeout(context.WithoutCancel(ctx), bypassUndoTime)
	defer cancel()
	var now map[string]any
	if err := c.get(undo, path, &now); err != nil {
		// What GitHub kept is unknown: put the old list back (fail
		// closed), so a retry starts from where it was.
		if perr := c.send(undo, http.MethodPut, path, rulesetBody(rs, old), nil); perr != nil {
			return false, errors.Join(ErrBypassStuck, putErr, err, perr)
		}
		if putErr != nil {
			return false, c.bypassErr(check, putErr)
		}
		return false, c.bypassErr(check, err)
	}
	got, _ := now["bypass_actors"].([]any)
	switch {
	case adminMode(got) == adminBypassMode:
		return adminMode(old) == "", nil // kept as asked, even if the change itself reported an error
	case putErr != nil && adminMode(got) == adminMode(old):
		return false, c.bypassErr(check, putErr) // not applied: nothing changed
	}
	// Not kept as asked (or not shown): put the old list back. If that
	// fails too, say so: the admin bypass may now cover direct pushes.
	if err := c.send(undo, http.MethodPut, path, rulesetBody(now, old), nil); err != nil {
		return false, errors.Join(ErrBypassMode, ErrBypassStuck, err)
	}
	if adminMode(old) != "" {
		return false, errors.Join(ErrBypassMode, ErrBypassWasWide)
	}
	return false, ErrBypassMode
}

// narrowAdmin is a copy of actors with the repository admin role's bypass
// mode set to pull_request; actors itself is left as it is.
func narrowAdmin(actors []any) []any {
	out := make([]any, 0, len(actors))
	for _, a := range actors {
		if m, ok := a.(map[string]any); ok && adminMode([]any{m}) != "" {
			c := make(map[string]any, len(m))
			for k, v := range m {
				c[k] = v
			}
			c["bypass_mode"] = adminBypassMode
			a = c
		}
		out = append(out, a)
	}
	return out
}

// adminMode is the bypass mode of the repository admin role in actors, or
// "" when it isn't listed.
func adminMode(actors []any) string {
	for _, a := range actors {
		m, ok := a.(map[string]any)
		if !ok || m["actor_type"] != adminActorType {
			continue
		}
		if id, _ := m["actor_id"].(float64); int64(id) != adminRoleID {
			continue
		}
		if mode, _ := m["bypass_mode"].(string); mode != "" {
			return mode
		}
		return bypassModeAlways // GitHub's default when no mode is given
	}
	return ""
}

// rulesetBody is the update of ruleset rs with actors as its bypass list,
// everything else as it is.
func rulesetBody(rs map[string]any, actors []any) map[string]any {
	body := map[string]any{"bypass_actors": actors}
	for _, k := range []string{"name", "target", "enforcement", "conditions", "rules"} {
		if v, ok := rs[k]; ok && v != nil {
			body[k] = v
		}
	}
	return body
}

// bypassErr turns an error from AllowAdminBypass's reads and writes into
// what it returns.
func (c *Client) bypassErr(check string, err error) error {
	err = planErr(err)
	var ge *Error
	if errors.As(err, &ge) && (ge.Status == http.StatusForbidden || ge.Status == http.StatusNotFound) {
		return &RulesetRefusedError{Ruleset: check, Err: err}
	}
	return err
}

package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/store"
)

// lockBody is a lock's body: the lock, and the versions of a preview's
// answer (none for a preview).
func lockBody(t *testing.T, lock string, preview map[string]any) string {
	t.Helper()
	b := map[string]any{"lock": lock}
	if preview != nil {
		b["versions"] = preview["versions"]
	}
	out, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

// previewLines is a preview's lines.
func previewLines(m map[string]any) []string {
	var out []string
	list, _ := m["lines"].([]any)
	for _, l := range list {
		out = append(out, str(l))
	}
	return out
}

// A lock at the organization: its confirmation lists the lower levels that
// set their own value; a lock sent with versions that moved is refused
// with the new preview; the lock holds for the project and its repository,
// which can't unlock it; values below are kept, and one can be forgotten
// at its level; unlocking lists them again, looser ones first, and they
// apply again.
func TestLevelsAPILockAndUnlock(t *testing.T) {
	t.Parallel()
	h, fl, answer, signedIn := ownerLevelsSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	fl.put(apiOrg, levels.Agents, levels.Entry{Value: levels.AgentRange{Fewest: 1, Most: 2}})
	fl.put(apiProject, levels.Agents, levels.Entry{Value: levels.AgentRange{Fewest: 1, Most: 3}})
	fl.put(apiRepo, levels.Agents, levels.Entry{Value: levels.AgentRange{Fewest: 2, Most: 4}})
	const lockURL = "/api/v1/levels/settings/agents/lock?org=acme"
	const previewURL = "/api/v1/levels/settings/agents/lock/preview?org=acme"

	code, preview, _ := levelsCall(t, h, http.MethodPost, previewURL, lockBody(t, "locked", nil), signedIn)
	want := "Locking stops 2 lower levels from using their own value: project Mobile app (1 to 3), repository acme/app (2 to 4)."
	if code != http.StatusOK || strings.Join(previewLines(preview), "\n") != want || preview["lock"] != "open" || preview["to"] != "locked" {
		t.Fatalf("preview: %d %v", code, preview)
	}
	if v, _ := preview["versions"].([]any); len(v) != 3 {
		t.Fatalf("preview versions: %v, want this level's and the 2 below", preview["versions"])
	}
	if n := len(fl.savesMade()); n != 0 {
		t.Fatalf("the preview saved %d changes", n)
	}
	// A level below changed since the preview: refused, with the new one.
	fl.put(apiRepo, levels.Agents, levels.Entry{Value: levels.AgentRange{Fewest: 2, Most: 5}})
	code, out, hd := levelsCall(t, h, http.MethodPut, lockURL, lockBody(t, "locked", preview), signedIn)
	problemOK(t, "moved", code, out, hd, http.StatusConflict, levelPreviewMovedText)
	again, _ := out["preview"].(map[string]any)
	if got := strings.Join(previewLines(again), "\n"); !strings.Contains(got, "repository acme/app (2 to 5)") {
		t.Errorf("the new preview: %q", got)
	}
	// Without versions at all: refused, never taken as "whatever is there".
	code, out, hd = levelsCall(t, h, http.MethodPut, lockURL, `{"lock": "locked"}`, signedIn)
	problemOK(t, "no versions", code, out, hd, http.StatusBadRequest, levelLockBodyText)
	if n := len(fl.savesMade()); n != 0 {
		t.Fatalf("refused locks saved %d changes", n)
	}

	code, out, _ = levelsCall(t, h, http.MethodPut, lockURL, lockBody(t, "locked", again), signedIn)
	if code != http.StatusOK || out["lock"] != "locked" || !strings.HasPrefix(str(out["message"]), "Locked.") {
		t.Fatalf("lock: %d %v", code, out)
	}
	saves := fl.savesMade()
	if len(saves) != 1 || saves[0].changes[0].Op != store.SetLock || saves[0].changes[0].Value != nil ||
		!strings.HasPrefix(saves[0].changes[0].Summary, "Agents at the same time: locked by organization acme. Locking stops 2 lower levels") {
		t.Fatalf("lock saved %+v", saves)
	}

	// The lock holds for the project and the repository.
	code, out, _ = levelsCall(t, h, http.MethodGet, "/api/v1/settings?repo=acme%2Fapp", "", signedIn)
	if m := inForce(t, out, levels.Agents); code != http.StatusOK || fromOf(m) != "org github.com:50 acme" || m["locked_by"] == nil {
		t.Fatalf("in force after the lock: %d %v", code, m)
	}
	for _, lock := range []string{"open", "locked"} {
		code, out, hd = levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/agents/lock/preview?project="+apiProjectID, lockBody(t, lock, nil), signedIn)
		problemOK(t, "the project under the lock: "+lock, code, out, hd, http.StatusConflict,
			"Agents at the same time is locked by organization acme, so this project can't lock or unlock it. An admin of acme can unlock it.")
		if lb, _ := out["locked_by"].(map[string]any); lb["level"] != "org" {
			t.Errorf("locked_by %v", out["locked_by"])
		}
	}
	// Kept, not deleted; "Use the locked value and forget mine" removes the
	// repository's.
	if e := fl.level(apiRepo).Level.Settings[levels.Agents]; e.Value != (levels.AgentRange{Fewest: 2, Most: 5}) {
		t.Fatalf("the repository's value after the lock: %+v, want it kept", e)
	}
	if code, out, _ := levelsCall(t, h, http.MethodDelete, "/api/v1/levels/settings/agents?repo=acme%2Fapp&version=2", "", signedIn); code != http.StatusOK || out["set"] != false {
		t.Fatalf("forget mine: %d %v", code, out)
	}

	// Unlocking: the project's 1 to 3 is looser than the locked 1 to 2.
	code, preview, _ = levelsCall(t, h, http.MethodPost, previewURL, lockBody(t, "open", nil), signedIn)
	wantLines := []string{
		"Looser: project Mobile app's own value of agents at the same time applies again (1 to 3); it is looser than the locked value (1 to 2).",
		"Unlocking lets 1 lower level use its own value again: project Mobile app (1 to 3).",
	}
	if code != http.StatusOK || strings.Join(previewLines(preview), "\n") != strings.Join(wantLines, "\n") || preview["looser"] != true {
		t.Fatalf("unlock preview: %d %v", code, preview)
	}
	code, out, _ = levelsCall(t, h, http.MethodPut, lockURL, lockBody(t, "open", preview), signedIn)
	if code != http.StatusOK || out["lock"] != "open" {
		t.Fatalf("unlock: %d %v", code, out)
	}
	if s := fl.savesMade(); !strings.Contains(s[len(s)-1].changes[0].Summary, "Looser: project Mobile app") {
		t.Errorf("the unlock's one line has no Looser: line: %q", s[len(s)-1].changes[0].Summary)
	}
	_, out, _ = levelsCall(t, h, http.MethodGet, "/api/v1/settings?repo=acme%2Fapp", "", signedIn)
	if m := inForce(t, out, levels.Agents); fromOf(m) != "project "+apiProjectID+" Mobile app" || m["locked_by"] != nil {
		t.Fatalf("in force after the unlock: %v", m)
	}
}

// Locking a setting the level doesn't set copies the value in force there
// in the same save, and that value is the one before floors: for risky
// files the nearest set list, without the patterns a floor adds.
func TestLevelsAPILockCopiesValueBeforeFloors(t *testing.T) {
	t.Parallel()
	h, fl, answer, signedIn := ownerLevelsSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	fl.put(apiOrg, levels.Label, levels.Entry{Value: "org-ready"})
	_, preview, _ := levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/label/lock/preview?project="+apiProjectID, lockBody(t, "locked", nil), signedIn)
	if got := previewLines(preview); len(got) != 1 || got[0] != "No lower level sets its own value, so locking stops none." {
		t.Fatalf("preview: %v", preview)
	}
	if code, out, _ := levelsCall(t, h, http.MethodPut, "/api/v1/levels/settings/label/lock?project="+apiProjectID, lockBody(t, "locked", preview), signedIn); code != http.StatusOK ||
		out["value"] != "org-ready" || out["set"] != true || out["lock"] != "locked" {
		t.Fatalf("lock: %d %v", code, out)
	}
	if s := fl.savesMade(); len(s) != 1 || s[0].changes[0].Value != "org-ready" || s[0].level != apiProject {
		t.Fatalf("saved %+v; want the organization's value copied in the lock's save", s)
	}

	// A floor from the server ("only stricter" agents, most 2) lowers what
	// is in force at the project; the lock copies the organization's value
	// as set.
	cfg := config.Default()
	cfg.Pace.MinAgents, cfg.Pace.MaxAgents = 1, 2
	cfg.Lock.Modes = map[string]string{"agents": config.LockStricter}
	app := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Config: cfg}
	set := levels.AgentRange{Fewest: 1, Most: 5}
	org := &store.StoredLevel{Level: levels.Level{Ref: apiOrg, Settings: map[levels.Setting]levels.Entry{levels.Agents: {Value: set}}}}
	project := &store.StoredLevel{Level: levels.Level{Ref: apiProject, Settings: map[levels.Setting]levels.Entry{}}}
	c := &levelCall{ref: apiProject, chain: store.StoredChain{Org: org, Project: project}, own: project, db: newAPILevels()}
	eff, err := levels.Resolve(chainTo(c), serverLevelOf(cfg))
	if err != nil {
		t.Fatal(err)
	}
	if got := eff.Get(levels.Agents).Value; got != (levels.AgentRange{Fewest: 1, Most: 2}) {
		t.Fatalf("in force at the project: %v; the test needs the floor to change it", got)
	}
	plan, p := app.planLock(context.Background(), c, mustLookup(t, levels.Agents), "locked")
	if p != nil {
		t.Fatal(p.detail)
	}
	if plan.copy != set {
		t.Errorf("copied %v, want the organization's value as set (%v), not the one the floor changed", plan.copy, set)
	}
}

// A lock that copies the value from a level above is refused when that
// level's value changed since the preview (#3010): the copied value would
// no longer be the one the confirmation showed.
func TestLevelsAPILockRefusedWhenTheCopiedValueMoved(t *testing.T) {
	t.Parallel()
	h, fl, answer, signedIn := ownerLevelsSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	const previewURL = "/api/v1/levels/settings/label/lock/preview?project=" + apiProjectID
	const lockURL = "/api/v1/levels/settings/label/lock?project=" + apiProjectID
	fl.put(apiOrg, levels.Label, levels.Entry{Value: "org-ready"})
	_, preview, _ := levelsCall(t, h, http.MethodPost, previewURL, lockBody(t, "locked", nil), signedIn)
	if v, _ := preview["versions"].([]any); len(v) != 2 {
		t.Fatalf("preview versions: %v, want this level's and the organization's", preview["versions"])
	}
	fl.put(apiOrg, levels.Label, levels.Entry{Value: "org-other"})
	code, out, hd := levelsCall(t, h, http.MethodPut, lockURL, lockBody(t, "locked", preview), signedIn)
	problemOK(t, "the organization's value moved", code, out, hd, http.StatusConflict, levelPreviewMovedText)
	if n := len(fl.savesMade()); n != 0 {
		t.Fatalf("the refused lock saved %d changes", n)
	}
	again, _ := out["preview"].(map[string]any)
	if code, out, _ := levelsCall(t, h, http.MethodPut, lockURL, lockBody(t, "locked", again), signedIn); code != http.StatusOK || out["value"] != "org-other" {
		t.Fatalf("lock with the new preview: %d %v", code, out)
	}
}

func mustLookup(t *testing.T, s levels.Setting) levels.Def {
	t.Helper()
	d, ok := levels.Lookup(s)
	if !ok {
		t.Fatalf("no setting %s", s)
	}
	return d
}

// Locks refused: "only stricter" for a setting without a stricter
// direction, at a repository, with nothing to lock, for a person who may
// not change the level, and with an access key.
func TestLevelsAPILockRefusals(t *testing.T) {
	t.Parallel()
	h, fl, answer, signedIn := ownerLevelsSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	fl.put(apiOrg, levels.Label, levels.Entry{Value: "org-ready"})
	code, out, hd := levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/label/lock/preview?org=acme", lockBody(t, "stricter", nil), signedIn)
	problemOK(t, "stricter label", code, out, hd, http.StatusUnprocessableEntity,
		"Task label has no stricter direction, so lower levels can either change it or not: lock it, or leave it open.")
	code, out, hd = levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/label/lock/preview?repo=acme%2Fapp", lockBody(t, "locked", nil), signedIn)
	problemOK(t, "at a repository", code, out, hd, http.StatusUnprocessableEntity, levelRepoLockText)
	code, out, hd = levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/label/lock/preview?org=acme", lockBody(t, "shut", nil), signedIn)
	problemOK(t, "an unknown lock", code, out, hd, http.StatusBadRequest, levelLockBodyText)
	code, out, hd = levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/reviewers/lock/preview?org=acme", lockBody(t, "locked", nil), signedIn)
	problemOK(t, "nothing to lock", code, out, hd, http.StatusUnprocessableEntity,
		"Trusted reviewer accounts isn't set anywhere yet, so there's no value to lock. Set it here first, then lock it.")
	code, out, hd = levelsCall(t, h, http.MethodPut, "/api/v1/levels/settings/label/lock?org=acme", `{"lock": "locked", "versions": []}`, bearer("shared-token"))
	problemOK(t, "an access key", code, out, hd, http.StatusForbidden, msgAgentsCantChangeSettings)
	answer("octo", `{"state":"active","role":"member","user":{"login":"octo","id":1},"organization":{"login":"acme","id":50}}`, http.StatusOK)
	if code, _, _ := levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/label/lock/preview?org=acme", lockBody(t, "locked", nil), signedIn); code != http.StatusForbidden {
		t.Errorf("a member's preview: %d, want 403", code)
	}
	if n := len(fl.savesMade()); n != 0 {
		t.Errorf("refusals saved %d changes", n)
	}
}

// "Restore the previous version" puts back the value before the last
// change, checked as a PUT of it; restoring again undoes it; a version
// that moved, or a last change that was to the lock, is refused.
func TestLevelsAPIRestore(t *testing.T) {
	t.Parallel()
	h, fl, answer, signedIn := ownerLevelsSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	const url = "/api/v1/levels/settings/label?project=" + apiProjectID
	const restore = "/api/v1/levels/settings/label/restore?project=" + apiProjectID
	for i, v := range []string{"one", "two"} {
		if code, out, _ := levelsCall(t, h, http.MethodPut, url, putBody(t, v, float64(i)), signedIn); code != http.StatusOK {
			t.Fatalf("PUT %s: %d %v", v, code, out)
		}
	}
	code, out, hd := levelsCall(t, h, http.MethodPut, restore, `{"version": 1}`, signedIn)
	problemOK(t, "an older version", code, out, hd, http.StatusConflict, (&store.ConflictError{}).Error())
	code, out, hd = levelsCall(t, h, http.MethodPut, restore, `{}`, signedIn)
	problemOK(t, "no version", code, out, hd, http.StatusBadRequest, levelRestoreBodyText)

	code, out, _ = levelsCall(t, h, http.MethodPut, restore, `{"version": 2}`, signedIn)
	if code != http.StatusOK || out["value"] != "one" || out["version"] != float64(3) || out["message"] != "Restored the previous version." {
		t.Fatalf("restore: %d %v", code, out)
	}
	if s := fl.savesMade(); s[len(s)-1].changes[0].Summary != "Task label: restored the version before for project Mobile app." {
		t.Errorf("the restore's one line: %q", s[len(s)-1].changes[0].Summary)
	}
	// Undo the restore.
	if code, out, _ := levelsCall(t, h, http.MethodPut, restore, `{"version": 3}`, signedIn); code != http.StatusOK || out["value"] != "two" || out["version"] != float64(4) {
		t.Fatalf("undo the restore: %d %v", code, out)
	}
	// Back before the first value: the project uses the level above's.
	fl.put(apiProject, levels.Instructions, levels.Entry{Value: "Be brief."})
	fl.mu.Lock()
	fl.history["project|"+apiProjectID+"|instructions"] = []store.HistoryEntry{{Version: 1, LockBefore: levels.Open}}
	fl.mu.Unlock()
	if code, out, _ := levelsCall(t, h, http.MethodPut, "/api/v1/levels/settings/instructions/restore?project="+apiProjectID, `{"version": 1}`, signedIn); code != http.StatusOK || out["set"] != false {
		t.Fatalf("restore to not set: %d %v", code, out)
	}
	// The last change was to the lock: answered by the lock question.
	_, preview, _ := levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/label/lock/preview?project="+apiProjectID, lockBody(t, "locked", nil), signedIn)
	if code, out, _ := levelsCall(t, h, http.MethodPut, "/api/v1/levels/settings/label/lock?project="+apiProjectID, lockBody(t, "locked", preview), signedIn); code != http.StatusOK {
		t.Fatalf("lock: %d %v", code, out)
	}
	code, out, hd = levelsCall(t, h, http.MethodPut, restore, `{"version": 5}`, signedIn)
	problemOK(t, "after a lock", code, out, hd, http.StatusConflict, "Task label was last changed here by its lock. Answer the lock question again instead of restoring.")
	// Nothing earlier kept.
	code, out, hd = levelsCall(t, h, http.MethodPut, "/api/v1/levels/settings/claim_minutes/restore?project="+apiProjectID, `{"version": 0}`, signedIn)
	problemOK(t, "nothing kept", code, out, hd, http.StatusNotFound, "Take a task back after has no earlier version here to restore.")
}

// A restore by someone who may read the level but not change it, or with
// an access key, is refused as a lock is, before any history is read: no
// "no earlier version", "changed by its lock" or version answer (#4358).
func TestLevelsAPIRestoreRefusedFirst(t *testing.T) {
	t.Parallel()
	h, fl, answer, signedIn := ownerLevelsSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	const url = "/api/v1/levels/settings/label?project=" + apiProjectID
	for i, v := range []string{"one", "two"} {
		if code, out, _ := levelsCall(t, h, http.MethodPut, url, putBody(t, v, float64(i)), signedIn); code != http.StatusOK {
			t.Fatalf("PUT %s: %d %v", v, code, out)
		}
	}
	saved := len(fl.savesMade())
	answer("octo", acmeMember, http.StatusOK)
	// The text a member's refused lock gets.
	lcode, lock, _ := levelsCall(t, h, http.MethodPost, "/api/v1/levels/settings/label/lock/preview?project="+apiProjectID, lockBody(t, "locked", nil), signedIn)
	if lcode != http.StatusForbidden || lock["detail"] == "" {
		t.Fatalf("a member's lock: %d %v", lcode, lock)
	}
	fl.mu.Lock()
	fl.noHistory = t
	fl.mu.Unlock()
	for _, tc := range []struct{ name, setting, body string }{
		{"the version now", "label", `{"version": 2}`},
		{"an older version", "label", `{"version": 1}`},
		{"nothing kept", "claim_minutes", `{"version": 0}`},
	} {
		target := "/api/v1/levels/settings/" + tc.setting + "/restore?project=" + apiProjectID
		code, out, hd := levelsCall(t, h, http.MethodPut, target, tc.body, signedIn)
		problemOK(t, "member, "+tc.name, code, out, hd, http.StatusForbidden, str(lock["detail"]))
		code, out, hd = levelsCall(t, h, http.MethodPut, target, tc.body, signedIn, bearer("shared-token"))
		problemOK(t, "access key, "+tc.name, code, out, hd, http.StatusForbidden, msgAgentsCantChangeSettings)
	}
	if n := len(fl.savesMade()); n != saved {
		t.Errorf("refused restores saved %d changes", n-saved)
	}
}

// "Use the parent value" at the level that locks the setting is refused
// with the sentence saying what to do, 409 and no "try again" (#216), by
// DELETE and by a restore back to not set; and the store's own refusal
// (store.ErrLockNeedsValue) is answered the same way.
func TestLevelsAPIUseParentUnderOwnLock(t *testing.T) {
	t.Parallel()
	h, fl, answer, signedIn := ownerLevelsSite(t)
	answer("octo", acmeAdmin, http.StatusOK)
	const want = "Project Mobile app locks Task label, and a lock needs a value here. Unlock it first, then use the level above's value."
	fl.put(apiProject, levels.Label, levels.Entry{Value: "two", Lock: levels.Locked})
	saves := len(fl.savesMade())
	code, out, hd := levelsCall(t, h, http.MethodDelete, "/api/v1/levels/settings/label?project="+apiProjectID+"&version=1", "", signedIn)
	problemOK(t, "DELETE at the locking level", code, out, hd, http.StatusConflict, want)
	if hd.Get("Retry-After") != "" {
		t.Errorf("DELETE at the locking level: Retry-After %q, want none", hd.Get("Retry-After"))
	}
	// A restore back to before the first value, at the locking level.
	fl.mu.Lock()
	fl.history["project|"+apiProjectID+"|label"] = []store.HistoryEntry{{Version: 1, LockBefore: levels.Locked}}
	fl.mu.Unlock()
	code, out, hd = levelsCall(t, h, http.MethodPut, "/api/v1/levels/settings/label/restore?project="+apiProjectID, `{"version": 1}`, signedIn)
	problemOK(t, "restore to not set at the locking level", code, out, hd, http.StatusConflict, want)
	if n := len(fl.savesMade()); n != saves {
		t.Errorf("%d saves made, want none", n-saves)
	}
	fl.mu.Lock()
	e := fl.level(apiProject).Level.Settings[levels.Label]
	fl.mu.Unlock()
	if e.Value != "two" || e.Lock != levels.Locked {
		t.Errorf("the project's label is now %+v, want kept", e)
	}
	// The store's refusal, as when the lock was set meanwhile.
	fl.mu.Lock()
	fl.saveErr = store.UseParentUnderOwnLock(apiProject, "Task label")
	fl.mu.Unlock()
	fl.put(apiProject, levels.Instructions, levels.Entry{Value: "Be brief."})
	code, out, hd = levelsCall(t, h, http.MethodDelete, "/api/v1/levels/settings/instructions?project="+apiProjectID+"&version=1", "", signedIn)
	problemOK(t, "the store's refusal", code, out, hd, http.StatusConflict, want)
	if hd.Get("Retry-After") != "" {
		t.Errorf("the store's refusal: Retry-After %q, want none", hd.Get("Retry-After"))
	}
}

// Rules for agents and references under a lock from above: removing one
// or keeping them is saved, adding or changing one is refused with the
// lock's words, under a lock Mergepace doesn't know too (fail closed).
func TestLevelsAPIRulesBelowLock(t *testing.T) {
	t.Parallel()
	for _, lock := range []levels.Lock{levels.Locked, "frozen"} {
		h, fl, answer, signedIn := ownerLevelsSite(t)
		answer("octo", acmeAdmin, http.StatusOK)
		fl.put(apiOrg, levels.AgentRules, levels.Entry{Value: []agentrules.Block{{Title: "Org rule", Text: "From the organization."}}, Lock: lock})
		fl.put(apiOrg, levels.References, levels.Entry{Lock: lock})
		a := agentrules.Block{Title: "Tests first", Text: "Every change ships with its tests."}
		b := agentrules.Block{Title: "Small steps", Text: "One change per pull request."}
		fl.put(apiProject, levels.AgentRules, levels.Entry{Value: []agentrules.Block{a, b}})
		style := agentrules.Reference{Source: "web", Address: "https://example.com/style", Title: "Style guide"}
		fl.put(apiProject, levels.References, levels.Entry{Value: []agentrules.Reference{style}})
		url := "/api/v1/levels/settings/agent_rules?project=" + apiProjectID

		code, out, hd := levelsCall(t, h, http.MethodPut, url, putBody(t, []agentrules.Block{a, b, {Title: "New", Text: "Added under the lock."}}, 1), signedIn)
		problemOK(t, string(lock)+": add", code, out, hd, http.StatusConflict,
			`acme locked rules: you can't add a rule here. Remove Rule 3 ("New"), or ask an admin of acme to unlock rules.`)
		if lb, _ := out["locked_by"].(map[string]any); lb["level"] != "org" {
			t.Errorf("%s: locked_by %v", lock, out["locked_by"])
		}
		code, out, hd = levelsCall(t, h, http.MethodPut, url, putBody(t, []agentrules.Block{{Title: a.Title, Text: "Changed."}, b}, 1), signedIn)
		problemOK(t, string(lock)+": change", code, out, hd, http.StatusConflict,
			`acme locked rules: you can remove this block, not change it. Rule 1 ("Tests first") was changed: put it back as it was, or remove it.`)
		if n := len(fl.savesMade()); n != 0 {
			t.Fatalf("%s: %d saves after refusals", lock, n)
		}
		if code, out, _ := levelsCall(t, h, http.MethodPut, url, putBody(t, []agentrules.Block{b}, 1), signedIn); code != http.StatusOK {
			t.Fatalf("%s: remove a rule: %d %v", lock, code, out)
		}
		refURL := "/api/v1/levels/settings/references?project=" + apiProjectID
		code, out, hd = levelsCall(t, h, http.MethodPut, refURL, putBody(t, []agentrules.Reference{style, {Source: "web", Address: "https://example.com/new", Title: "New"}}, 1), signedIn)
		problemOK(t, string(lock)+": add a reference", code, out, hd, http.StatusConflict,
			`acme locked references: you can't add a reference here. Remove Reference 2 ("New"), or ask an admin of acme to unlock references.`)
		if code, out, _ := levelsCall(t, h, http.MethodPut, refURL, putBody(t, []agentrules.Reference{style}, 1), signedIn); code != http.StatusOK {
			t.Fatalf("%s: keep the references: %d %v", lock, code, out)
		}
		if n := len(fl.savesMade()); n != 2 {
			t.Errorf("%s: %d saves, want 2", lock, n)
		}
	}
}

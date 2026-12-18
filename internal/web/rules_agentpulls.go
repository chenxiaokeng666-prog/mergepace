package web

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/settings"
)

// ---- Which pull requests come from agents (#323) --------------------------
//
// docs/design/ui/README.md, new work item 5, and the Rules mockup's "More
// settings": two lists, branch prefixes and accounts, whose pull requests
// count as agents' here (levels.AgentDetection, saved in the repository's
// settings). They are added to the server's lists, never instead of them.
// Each save is made at once and shows the Saved line with Undo (one saving
// model, "Layout (amendment, 2026-11-20)"). Taking an entry off makes fewer
// pull requests count as agents', which is looser (levels' stricter way:
// "more prefixes and accounts"), so that asks "Looser:" first.

// savedAgents is ?saved= after a save of the agents' lists.
const savedAgents = "agents"

// tasksJump is ?open= that opens More settings on Where tasks come from.
const tasksJump = "tasks"

// agentsJump is ?open= that opens More settings on the agents' lists.
const agentsJump = "agents"

// The actions of the agents' lists: Save, and "Use the server's value"
// (both lists cleared).
const (
	agentsSave   = "save"
	agentsServer = "server"
)

// agentsMaxForm bounds the form: 20 entries of 100 characters in each list,
// with room to spare.
const agentsMaxForm = 16 << 10

// agentsView is "Which pull requests come from agents".
type agentsView struct {
	Repo string
	// Prefixes and Authors are the repository's own entries, one per line
	// (or as sent, when a save was refused or asks first).
	Prefixes, Authors string
	// ServerPrefixes and ServerAuthors are the server's lists, one per
	// line: the fields' placeholders when the repository has none.
	ServerPrefixes, ServerAuthors string
	// ServerText says the server's lists in a sentence.
	ServerText string
	// Own: the repository has entries of its own; without them the
	// section shows "From server".
	Own bool
	// CanEdit: an admin, with saved settings read and not being moved.
	// Otherwise the fields are shown disabled (Note says why, when it
	// isn't "not an admin").
	CanEdit bool
	Note    string
	// Version is the version of the repository's own entries shown, sent
	// with every save: a save from a page that is out of date saves
	// nothing.
	Version string
	// PrefixError and AuthorError are the fields' problems.
	PrefixError, AuthorError string
	// Problem is why a save saved nothing (not tied to one field); Stale
	// says the lists changed since the page was shown.
	Problem string
	Stale   bool
	// Looser are the "Looser:" lines of a save not made yet; Confirm and
	// Action are what "Use it" sends back.
	Looser          []string
	Confirm, Action string
	// Unchanged: the last save changed nothing.
	Unchanged bool
	// Branch is the "Branch names" row drawn under this section (#3394).
	Branch *branchView
}

// agentsVersion is the version of the repository's own entries.
func agentsVersion(prefixes, authors []string) string {
	sum := sha256.Sum256([]byte(strings.Join(prefixes, "\n") + "\x00" + strings.Join(authors, "\n")))
	return hex.EncodeToString(sum[:12])
}

// agentsOwn is the repository's own entries in st, less the server's (as a
// level keeps them: levels.Copy).
func agentsOwn(st settings.Settings, base config.Config) levels.Detection {
	return levels.Detection{BranchPrefixes: st.AgentBranchPrefixes, Authors: st.AgentAuthors}.
		Without(levels.Detection{BranchPrefixes: base.Agents.BranchPrefixes, Authors: base.Agents.Authors})
}

// detectionMaxText bounds a Detection in words: longer than other values,
// so two lists that differ late still read differently.
const detectionMaxText = 200

// ownDetectionWords is a repository's own agent entries v (a level's value:
// nil when it adds none) in words: "none added" for none. ok is false for
// a value of another type.
func ownDetectionWords(v any) (string, bool) {
	switch x := v.(type) {
	case nil:
		return "none added", true
	case levels.Detection:
		if len(x.BranchPrefixes)+len(x.Authors) == 0 {
			return "none added", true
		}
		return detectionText(x, detectionMaxText), true
	}
	return "", false
}

// detectionText is d in words, at most max characters: "branches claude/,
// codex/; accounts my-bot", or "none".
func detectionText(d levels.Detection, max int) string {
	var parts []string
	if len(d.BranchPrefixes) > 0 {
		parts = append(parts, "branches "+strings.Join(d.BranchPrefixes, ", "))
	}
	if len(d.Authors) > 0 {
		parts = append(parts, "accounts "+strings.Join(d.Authors, ", "))
	}
	if len(parts) == 0 {
		return "none"
	}
	out := strings.Join(parts, "; ")
	if r := []rune(out); len(r) > max {
		out = string(r[:max]) + "…"
	}
	return out
}

// agentsViewFor is the section for the Rules form sf, as saved, with what
// ?saved= says.
func (s *Server) agentsViewFor(r *http.Request, repo string, sf *settingsForm) *agentsView {
	if s.Settings == nil || sf == nil {
		return nil
	}
	base := s.Settings.Base
	own := agentsOwn(sf.Settings, base)
	v := &agentsView{Repo: repo, Prefixes: strings.Join(own.BranchPrefixes, "\n"), Authors: strings.Join(own.Authors, "\n"),
		ServerPrefixes: strings.Join(base.Agents.BranchPrefixes, "\n"), ServerAuthors: strings.Join(base.Agents.Authors, "\n"),
		Own: len(own.BranchPrefixes)+len(own.Authors) > 0, CanEdit: sf.CanEdit && !sf.Loading && !sf.Moving,
		Version: agentsVersion(own.BranchPrefixes, own.Authors)}
	switch {
	case sf.CanEdit && sf.Loading:
		v.Note = "Saved settings are still loading. Try again in a minute."
	case sf.CanEdit && sf.GivenUp:
		v.Note = givenUpNote
	case sf.CanEdit && sf.Moving:
		v.Note = "This repository's settings are being moved just now. Try again in a minute."
	}
	v.ServerText = serverAgentsText(base)
	if r != nil && r.Method == http.MethodGet && r.URL.Query().Get("saved") == savedAgents {
		v.Unchanged = r.URL.Query().Get("unchanged") == "1"
	}
	v.Branch = s.branchViewFor(r, repo, sf, v.CanEdit, v.Note)
	return v
}

// serverAgentsText is the server's lists in a sentence.
func serverAgentsText(base config.Config) string {
	p, a := "no branch prefixes", "no accounts"
	if l := base.Agents.BranchPrefixes; len(l) > 0 {
		p = "branches starting with " + strings.Join(l, ", ")
	}
	if l := base.Agents.Authors; len(l) > 0 {
		a = "pull requests opened by " + strings.Join(l, ", ")
	}
	return "This server already counts " + p + ", and " + a + ". What you add here counts too."
}

// agentsLooser is the "Looser:" lines of saving next over cur (each the
// repository's own entries): the entries taken off, whose pull requests no
// longer count as agents' here. base is the server's, which stay.
func agentsLooser(cur, next levels.Detection, base config.Config) []string {
	gone := cur.Without(levels.Detection{
		BranchPrefixes: slices.Concat(next.BranchPrefixes, base.Agents.BranchPrefixes),
		Authors:        slices.Concat(next.Authors, base.Agents.Authors)})
	var lines []string
	if len(gone.BranchPrefixes) > 0 {
		lines = append(lines, "Looser: pull requests on branches starting with "+strings.Join(gone.BranchPrefixes, ", ")+" no longer count as agents', so the merge rules for agents no longer apply to them.")
	}
	if len(gone.Authors) > 0 {
		lines = append(lines, "Looser: pull requests opened by "+strings.Join(gone.Authors, ", ")+" no longer count as agents', so the merge rules for agents no longer apply to them.")
	}
	return lines
}

// agentsFieldErrors checks each list as a save would (settings.Validate),
// so a problem shows on its own field. A list with no problem has "".
func agentsFieldErrors(repo string, base config.Config, prefixes, authors []string) (prefixErr, authorErr string) {
	row := settings.From(repo, base)
	if row.Validate() != nil {
		return "", "" // the save says it, not tied to a field
	}
	p := row
	p.AgentBranchPrefixes = prefixes
	if err := p.Validate(); err != nil {
		prefixErr = "Nothing was saved. " + err.Error()
	}
	a := row
	a.AgentAuthors = authors
	if err := a.Validate(); err != nil {
		authorErr = "Nothing was saved. " + err.Error()
	}
	return prefixErr, authorErr
}

// saveAgentPRs is POST /r/<owner>/<name>/rules/agents: Save (action=save,
// with branch_prefixes and agent_authors, one entry per line) and "Use the
// server's value" (action=server: both lists cleared). Admin access is
// checked again here, whatever the page showed. The save is made only when
// the version sent (v) is still the one in force, read again under the
// settings lock; one that takes entries off shows the "Looser:" lines
// first and saves only once "Use it" sends them back (confirm). Saved
// through updateHeld: the repository's settings, and its level when there
// is one.
func (s *Server) saveAgentPRs(w http.ResponseWriter, r *http.Request) {
	w = s.hxRulesBody(w, r)
	if s.Settings == nil {
		http.NotFound(w, r)
		return
	}
	repo, ok := s.pathRepo(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, agentsMaxForm+branchMaxForm)
	if err := r.ParseForm(); err != nil {
		http.Error(w, formTooLarge, http.StatusRequestEntityTooLarge)
		return
	}
	action := r.PostFormValue("action")
	if action == branchSave || action == branchServer {
		s.saveBranchNames(w, r, repo, action)
		return
	}
	prefixes, authors := splitList(r.PostFormValue("branch_prefixes")), splitList(r.PostFormValue("agent_authors"))
	// show answers with the page and edit saying what happened; nothing is
	// saved. The fields keep what was sent, except on a page that was out
	// of date (stale), which shows the lists as they are now.
	show := func(code int, stale bool, edit func(v *agentsView)) {
		sf := s.formFor(r, repo)
		v := s.agentsViewFor(r, repo, sf)
		if v != nil {
			if action == agentsSave && !stale {
				v.Prefixes, v.Authors = strings.Join(prefixes, "\n"), strings.Join(authors, "\n")
			}
			edit(v)
		}
		sf.Agents = v
		mf := s.newMergeForm(r, repo)
		mf.Jump = agentsJump
		if code == http.StatusServiceUnavailable {
			w.Header().Set("Retry-After", "60")
		}
		w.WriteHeader(code)
		s.renderRules(w, r, repo, mf, sf)
	}
	problem := func(code int, msg string) { show(code, false, func(v *agentsView) { v.Problem = msg }) }
	if ok, p := s.mayEdit(r.Context(), r, repo); !ok {
		if p != "" {
			problem(http.StatusServiceUnavailable, p)
			return
		}
		problem(http.StatusForbidden, "Nothing was saved: only the repository's admins can change which pull requests come from agents.")
		return
	}
	if !s.settingsReady() {
		problem(http.StatusServiceUnavailable, "Nothing was saved: saved settings are still loading. Try again in a minute.")
		return
	}
	if _, _, err := s.editChecked(r.Context(), repo); editStop(err) {
		problem(http.StatusServiceUnavailable, "Nothing was saved: "+err.Error())
		return
	}
	base := s.Settings.Base
	switch action {
	case agentsServer:
		prefixes, authors = nil, nil
	case agentsSave:
		if pe, ae := agentsFieldErrors(repo, base, prefixes, authors); pe != "" || ae != "" {
			show(http.StatusUnprocessableEntity, false, func(v *agentsView) { v.PrefixError, v.AuthorError = pe, ae })
			return
		}
	default:
		problem(http.StatusUnprocessableEntity, "Nothing was saved. Reload the page and try again.")
		return
	}
	next := agentsOwn(settings.Settings{AgentBranchPrefixes: prefixes, AgentAuthors: authors}, base)
	sent, confirm := r.PostFormValue("v"), postedConfirm(r)
	by, at := s.user(r), s.Now().UTC()
	type result int
	const (
		saved result = iota
		unchanged
		stale
		ask
	)
	var (
		out   result
		lines []string
	)
	_, _, err := s.updateHeld(r.Context(), s.heldByOf(r), repo, func(st *settings.Settings) {
		lines = nil
		cur := agentsOwn(*st, base)
		switch {
		case agentsVersion(cur.BranchPrefixes, cur.Authors) == agentsVersion(next.BranchPrefixes, next.Authors):
			out = unchanged // a second click, or the same change made meanwhile
			return
		case sent != agentsVersion(cur.BranchPrefixes, cur.Authors):
			out = stale
			return
		}
		lines = agentsLooser(cur, next, base)
		if len(lines) > 0 && confirm != looserKey(lines) {
			out = ask
			return
		}
		out = saved
		st.AgentBranchPrefixes, st.AgentAuthors = next.BranchPrefixes, next.Authors
		st.UpdatedBy, st.UpdatedAt = by, at
	})
	switch {
	case err != nil:
		code, msg, held := heldRefused(err, saveErrCode(w, err))
		if !held {
			msg = "Nothing was saved: " + msg
		}
		problem(code, msg)
		return
	case out == stale:
		show(http.StatusConflict, true, func(v *agentsView) { v.Stale = true })
		return
	case out == ask:
		show(http.StatusConflict, false, func(v *agentsView) { v.Looser, v.Confirm, v.Action = lines, looserKey(lines), action })
		return
	}
	to := repoPath(repo) + "/rules?saved=" + savedAgents + "&open=" + agentsJump
	if out == unchanged {
		http.Redirect(w, r, to+"&unchanged=1#agent-prs", http.StatusSeeOther)
		return
	}
	for _, l := range lines {
		s.Log.Info("settings change", "repo", repo, "by", by, "change", l)
	}
	s.Log.Info("settings saved", "repo", repo, "by", by, "setting", string(levels.AgentDetection))
	// Which rules a pull request gets changed: decide again.
	s.forgetMerge(repo)
	s.forgetRulesFacts(repo)
	s.queueRepoChecks(repo)
	s.afterSettings(repo)
	http.Redirect(w, r, to+"&changed="+string(levels.AgentDetection)+"#saved-line", http.StatusSeeOther)
}

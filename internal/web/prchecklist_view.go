package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"github.com/mergepace/mergepace/internal/prchecks"
	"github.com/mergepace/mergepace/internal/settings"
)

// ---- Rules › More: Pull request checklist (#6112, part of #6108) -----------
//
// The checklist's three lines (tests, docs, change note) and its four file
// lists (code, tests, docs, change-note files), folded away on the Rules
// page. Each field is inherited from the level above until this repository
// sets it (settings.Settings.PRChecklist). The checklist only reports, so
// the only looser change is turning a line off, which lists "Looser:" first.
// A locked level refuses a change in the same save that every setting uses
// (updateHeld).

// The actions of the checklist fold, sent to the rules form's address.
const (
	checklistSave  = "checklist_save"
	checklistReset = "checklist_reset"
)

// checklistJump opens the fold (?open=checklist).
const checklistJump = "checklist"

// checklistView is the "Pull request checklist" fold.
type checklistView struct {
	Repo, Held string
	CanEdit    bool
	Note       string
	// Version is the repository's own checklist settings as shown, sent
	// back with every save: a page that is out of date saves nothing.
	Version string
	// Tests, Docs and ChangeNote are the lines in force; the four lists
	// are the patterns in force, one per line.
	Tests, Docs, ChangeNote           bool
	Code, TestFiles, DocsFiles, Notes string
	Own                               bool
	Looser                            []string
	Confirm                           string
	Problem                           string
	Saved, Unchanged, Stale, Open     bool
}

// Summary is the fold's one line: which lines are on.
func (v *checklistView) Summary() string {
	var on []string
	for _, l := range []struct {
		name string
		on   bool
	}{{"tests", v.Tests}, {"docs", v.Docs}, {"change note", v.ChangeNote}} {
		if l.on {
			on = append(on, l.name)
		}
	}
	if len(on) == 0 {
		return "Off"
	}
	return "Checks " + strings.Join(on, ", ")
}

// checklistVersion is the version of a repository's own checklist settings.
func checklistVersion(c *prchecks.Settings) string {
	b, _ := json.Marshal(c)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:12])
}

// checklistLines is a pattern list as the field shows it: one per line.
func checklistLines(list []string) string { return strings.Join(list, "\n") }

// checklistParse reads a field: one pattern per line, blanks skipped, each
// once.
func checklistParse(text string) []string {
	out := []string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if line = strings.TrimSpace(line); line != "" && !slices.Contains(out, line) {
			out = append(out, line)
		}
	}
	return out
}

// checklistViewFor is the fold for the Rules form f, as saved.
func (s *Server) checklistViewFor(r *http.Request, repo string, f *mergeForm) *checklistView {
	if s.Settings == nil {
		return nil
	}
	cfg, err := s.repoConfigSaved(r.Context(), repo)
	if settingsStop(err) {
		cfg = s.Settings.Base
	}
	o := cfg.PRChecklistInForce()
	v := &checklistView{Repo: repo, Held: f.Held, CanEdit: f.CanEdit && !f.Loading, Note: f.EditNote,
		Tests: o.Tests, Docs: o.Docs, ChangeNote: o.ChangeNote,
		Code: checklistLines(o.CodeFiles), TestFiles: checklistLines(o.TestFiles), DocsFiles: checklistLines(o.DocsFiles), Notes: checklistLines(o.NoteFiles)}
	if st, _, serr := s.editChecked(r.Context(), repo); serr == nil {
		v.Own = st.PRChecklist != nil && !st.PRChecklist.IsZero()
		v.Version = checklistVersion(st.PRChecklist)
	} else {
		v.CanEdit = false
	}
	q := r.URL.Query()
	if r.Method == http.MethodGet && q.Get("open") == checklistJump {
		v.Open = true
		v.Saved = q.Get("saved") == checklistJump
		v.Unchanged = q.Get("unchanged") == "1"
	}
	return v
}

// checklistLooser is the "Looser:" lines of going from the lines in force
// before to those after: each line turned off.
func checklistLooser(before, after prchecks.Options) []string {
	var out []string
	for _, l := range []struct {
		name, what string
		was, now   bool
	}{
		{"tests", "a pull request that changes code but no test file", before.Tests, after.Tests},
		{"docs", "a pull request that changes code but no docs file", before.Docs, after.Docs},
		{"change note", "a pull request that adds no change note", before.ChangeNote, after.ChangeNote},
	} {
		if l.was && !l.now {
			out = append(out, "Looser: the pull request checklist no longer reminds about "+l.what+" ("+l.name+" line off). It never held a merge, so merges are decided as before.")
		}
	}
	return out
}

// saveChecklist saves the fold (action checklist_save, with tests, docs,
// change_note and the four lists; or checklist_reset, which goes back to
// what the levels above give), for an admin (saveMerge checked, fresh).
// Fields equal to what is in force keep what is saved, so an inherited
// value stays inherited. Turning a line off lists "Looser:" first and saves
// only once those exact lines come back confirmed.
func (s *Server) saveChecklist(w http.ResponseWriter, r *http.Request, repo string, f *mergeForm, action string) {
	show := func(code int, edit func(*checklistView)) {
		g := s.mergeFormFor(r, repo, f.CanEdit)
		if g.Checklist == nil {
			g.Checklist = &checklistView{Repo: repo}
		}
		g.Checklist.Open = true
		edit(g.Checklist)
		w.WriteHeader(code)
		s.renderMerge(w, r, repo, g, "")
	}
	reset := action == checklistReset
	// The form as sent, kept in the answer whatever happens.
	sent := checklistView{Tests: r.PostFormValue("tests") == "1", Docs: r.PostFormValue("docs") == "1", ChangeNote: r.PostFormValue("change_note") == "1",
		Code: r.PostFormValue("code_files"), TestFiles: r.PostFormValue("test_files"), DocsFiles: r.PostFormValue("docs_files"), Notes: r.PostFormValue("change_note_files")}
	keep := func(v *checklistView) {
		if !reset {
			v.Tests, v.Docs, v.ChangeNote = sent.Tests, sent.Docs, sent.ChangeNote
			v.Code, v.TestFiles, v.DocsFiles, v.Notes = sent.Code, sent.TestFiles, sent.DocsFiles, sent.Notes
		}
	}
	if !s.settingsReady() {
		show(http.StatusServiceUnavailable, func(v *checklistView) {
			v.Problem = "Nothing was saved: saved settings are still loading. Try again in a minute."
		})
		return
	}
	base := s.Settings.Base
	version, confirm, by, at := r.PostFormValue("v"), postedConfirm(r), s.user(r), s.Now().UTC()
	var (
		stale, unchanged bool
		looser           []string
		problem          error
	)
	_, _, err := s.updateHeld(r.Context(), s.heldByOf(r), repo, func(st *settings.Settings) {
		stale, unchanged, looser, problem = false, false, nil, nil
		if version != checklistVersion(st.PRChecklist) {
			stale = true
			return
		}
		was := st.Apply(base).PRChecklistInForce()
		next := ownChecklist(st.PRChecklist)
		if reset {
			if st.PRChecklist == nil {
				unchanged = true
				return
			}
			next = nil
		} else {
			next = applyChecklistForm(next, was, sent)
			if next != nil {
				if problem = next.Problem(); problem != nil {
					return
				}
			}
		}
		trial := *st
		trial.PRChecklist = next
		now := trial.Apply(base).PRChecklistInForce()
		if checklistVersion(next) == checklistVersion(st.PRChecklist) {
			unchanged = true
			return
		}
		if looser = checklistLooser(was, now); len(looser) > 0 && confirm != looserKey(looser) {
			return // never looser without "Looser:" first
		}
		looser = nil
		st.PRChecklist, st.UpdatedBy, st.UpdatedAt = next, by, at
	})
	if err == nil && problem != nil {
		err = problem
	}
	switch {
	case err != nil:
		code, msg, held := heldRefused(err, http.StatusUnprocessableEntity)
		if !held {
			msg = "Nothing was saved. " + msg
		}
		show(code, func(v *checklistView) { keep(v); v.Problem = msg })
		return
	case stale:
		show(http.StatusConflict, func(v *checklistView) {
			v.Problem = "Nothing was saved: these settings changed since you opened the page. They now show as they are; change them again if you still want to."
		})
		return
	case len(looser) > 0:
		show(http.StatusConflict, func(v *checklistView) { keep(v); v.Looser, v.Confirm = looser, looserKey(looser) })
		return
	}
	to := repoPath(repo) + "/rules?open=" + checklistJump
	if unchanged {
		http.Redirect(w, r, to+"&unchanged=1#more-checklist", http.StatusSeeOther)
		return
	}
	s.Log.Info("settings saved", "repo", repo, "by", by, "setting", "pr_checklist")
	s.afterSettings(repo)
	s.forgetMerge(repo)
	s.queueRepoChecks(repo)
	http.Redirect(w, r, to+"&saved="+checklistJump+"#more-checklist", http.StatusSeeOther)
}

// ownChecklist is a copy of the repository's own checklist settings to
// change (empty when it has none).
func ownChecklist(c *prchecks.Settings) *prchecks.Settings {
	if c == nil {
		return &prchecks.Settings{}
	}
	out := c.Clone()
	return &out
}

// applyChecklistForm puts the form's fields on own (the repository's own
// checklist settings, never nil here), where they differ from was, the
// checklist in force. nil when nothing is left set.
func applyChecklistForm(own *prchecks.Settings, was prchecks.Options, form checklistView) *prchecks.Settings {
	if form.Tests != was.Tests || form.Docs != was.Docs || form.ChangeNote != was.ChangeNote {
		// Each line explicitly, so one inherited "off" can't hide a line
		// turned on here.
		on := form.Tests || form.Docs || form.ChangeNote
		own.Enabled, own.Tests, own.Docs, own.ChangeNote = &on, &form.Tests, &form.Docs, &form.ChangeNote
	}
	for _, l := range []struct {
		text string
		was  []string
		to   *[]string
	}{{form.Code, was.CodeFiles, &own.CodeFiles}, {form.TestFiles, was.TestFiles, &own.TestFiles}, {form.DocsFiles, was.DocsFiles, &own.DocsFiles}, {form.Notes, was.NoteFiles, &own.ChangeNoteFiles}} {
		if list := checklistParse(l.text); !slices.Equal(list, l.was) {
			*l.to = list
		}
	}
	if own.IsZero() {
		return nil
	}
	return own
}

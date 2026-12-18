package web

import (
	"context"
	"html/template"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/why"
)

// The "why" pages (#1024; docs/design/trust, section 6): one page per pull
// request and per task with a timeline of what Mergepace decided about it,
// in plain words. The words come from the why package; this file reads the
// saved events and lays them out in the shared rows. Both pages are open to
// whoever may open the repository's Today page (pathRepo).
//
//   - GET /r/{owner}/{name}/pr/{n}
//   - GET /r/{owner}/{name}/task/{id}
//   - POST /r/{owner}/{name}/task/{id}: Accept on a task held as edited
//     after it was labelled (whyAccept below; #5320, trust design §7)

// WhyStore reads the saved events a "why" page is made from (*store.DB is
// one). Nil without a database: the pages then say so.
type WhyStore interface {
	WhyEventsForPR(ctx context.Context, repo string, pr int, now time.Time) ([]events.Event, error)
	WhyEventsForTask(ctx context.Context, repo, task string, now time.Time) ([]events.Event, error)
}

// whyReadWait bounds one read of a page's events.
const whyReadWait = 10 * time.Second

// whyTaskMax is the longest task reference a page takes.
const whyTaskMax = 200

// whyView is one "why" page.
type whyView struct {
	// Title is "Why pull request #7" or "Why task #41".
	Title string
	// Status is the card that opens the page.
	Status *uiStatus
	// Rows is the timeline, oldest first.
	Rows []uiRow
	// Held is a task's hold for an edit after it was labelled, with its
	// Accept; nil when the task isn't held. TaskHref is the task's page,
	// where Accept posts.
	Held     *whyHeld
	TaskHref string
}

func (s *Server) whyRoutes(mux *http.ServeMux) {
	mux.Handle("GET /r/{owner}/{name}/pr/{n}", s.ui(s.whyPR))
	mux.Handle("GET /r/{owner}/{name}/task/{id}", s.ui(s.whyTask))
	mux.Handle("POST /r/{owner}/{name}/task/{id}", s.ui(s.whyAccept))
}

// whyPRPath and whyTaskPath are the pages' addresses, for links to them.
func whyPRPath(repo string, pr int) string { return "/r/" + repo + "/pr/" + strconv.Itoa(pr) }
func whyTaskPath(repo, task string) string { return "/r/" + repo + "/task/" + url.PathEscape(task) }

func (s *Server) whyPR(w http.ResponseWriter, r *http.Request) {
	repo, ok := s.pathRepo(w, r)
	if !ok {
		return
	}
	n, err := strconv.Atoi(r.PathValue("n"))
	if err != nil || n <= 0 {
		s.notFound(w, r)
		return
	}
	title := "pull request #" + strconv.Itoa(n)
	v := s.whyFacts(r.Context(), repo, title, func(ctx context.Context, st WhyStore) ([]why.Line, error) {
		evs, err := st.WhyEventsForPR(ctx, repo, n, s.Now())
		return why.ForPR(evs, n), err
	})
	s.whyUndo(r, repo, n, v)
	s.renderWhy(w, r, repo, v)
}

// whyUndo adds "Undo this merge" to a pull request's page (#1017): the
// button for a merge Mergepace made that nobody undid yet, to people who
// may press it, or the revert's name once it is open. It reads only saved
// events (undoFacts) and posts nothing: the button leads to the page that
// asks first. A merge someone else made, or none, adds nothing.
func (s *Server) whyUndo(r *http.Request, repo string, n int, v *whyView) {
	if len(v.Rows) == 0 {
		return
	}
	u := s.undoFacts(repo, n)
	switch {
	case u.Revert != 0:
		v.Status = &uiStatus{Title: "Undone: #" + strconv.Itoa(u.Revert) + " reverts it", Text: "Mergepace asked " + u.Host + " to undo #" + strconv.Itoa(n) + ". The revert goes through the merge rules like any change.",
			Action: &uiAction{Label: "Open #" + strconv.Itoa(u.Revert) + " on " + u.Host, Href: pullURL(s.webBase(), repo, u.Revert)}, Link: v.Status.Link}
	case u.Refused == "":
		if may, _, _ := s.pageAccess(r.Context(), r, repo, false); may {
			v.Status.Action = &uiAction{Label: "Undo this merge", Href: undoMergePath(repo, n), Danger: true}
		}
	}
}

func (s *Server) whyTask(w http.ResponseWriter, r *http.Request) {
	repo, id, ok := s.whyTaskTarget(w, r)
	if !ok {
		return
	}
	v := s.whyTaskFacts(r.Context(), repo, id)
	v.Held = s.taskHold(r.Context(), r, repo, id)
	s.renderWhy(w, r, repo, v)
}

// whyTaskTarget reads the repository and the task from the address; false
// when it has answered (not found, or not yours to open).
func (s *Server) whyTaskTarget(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	repo, ok := s.pathRepo(w, r)
	if !ok {
		return "", "", false
	}
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || len(id) > whyTaskMax || !utf8.ValidString(id) || strings.ContainsFunc(id, func(c rune) bool { return c < ' ' || c == 0x7f }) {
		s.notFound(w, r)
		return "", "", false
	}
	return repo, id, true
}

// whyTaskFacts is task id's timeline.
func (s *Server) whyTaskFacts(ctx context.Context, repo, id string) *whyView {
	v := s.whyFacts(ctx, repo, "task "+id, func(ctx context.Context, st WhyStore) ([]why.Line, error) {
		evs, err := st.WhyEventsForTask(ctx, repo, id, s.Now())
		return why.ForTask(evs, id), err
	})
	v.TaskHref = whyTaskPath(repo, id)
	return v
}

// whyFacts reads a timeline with read and lays it out; what it is about
// (what, such as "pull request #7") only goes into the words.
func (s *Server) whyFacts(ctx context.Context, repo, what string, read func(context.Context, WhyStore) ([]why.Line, error)) *whyView {
	v := &whyView{Title: "Why " + what}
	back := &uiAction{Label: "Back to Today", Href: repoPath(repo) + "/today"}
	if s.Why == nil {
		v.Status = &uiStatus{Tone: toneWarn, Title: "Can't show " + what + " yet", Text: "Mergepace keeps no history without a database. Set one up, then come back.", Action: back}
		return v
	}
	ctx, cancel := context.WithTimeout(ctx, whyReadWait)
	defer cancel()
	lines, err := read(ctx, s.Why)
	if err != nil {
		s.Log.Warn("why page: reading the events", "repo", repo, "err", err)
		v.Status = &uiStatus{Tone: toneWarn, Title: "Couldn't read the history of " + what, Text: "Mergepace couldn't read what it saved. Reload the page in a minute.", Action: back}
		return v
	}
	if len(lines) == 0 {
		v.Status = &uiStatus{Title: "Nothing saved about " + what, Text: "Mergepace has nothing about it in the last 400 days.", Action: back}
		return v
	}
	v.Status = &uiStatus{Title: "What Mergepace decided about " + what, Text: "Oldest first, with the reason for each step.", Link: back}
	for _, l := range lines {
		row := uiRow{Title: l.Title, LineHTML: whyLine(l)}
		v.Rows = append(v.Rows, row)
	}
	return v
}

// whyLine is a line's reason and its time (or its first and last times
// when the same thing was seen again and again), every piece escaped.
func whyLine(l why.Line) template.HTML {
	out := template.HTML(template.HTMLEscapeString(l.Reason))
	if out != "" {
		out += " "
	}
	out += when(l.At)
	if !l.Until.IsZero() && !l.Until.Equal(l.At) {
		out += " to " + when(l.Until)
	}
	return out
}

func (s *Server) renderWhy(w http.ResponseWriter, r *http.Request, repo string, v *whyView) {
	s.renderWhyCode(w, r, repo, v, http.StatusOK)
}

// renderWhyCode is renderWhy answering with code; over htmx (Accept) only
// the held part, swapped in place.
func (s *Server) renderWhyCode(w http.ResponseWriter, r *http.Request, repo string, v *whyView, code int) {
	s.rememberRepo(w, r, repo)
	d := s.page(r, pageData{Title: v.Title + " in " + repo, Repo: repo, Tab: tabToday, Why: v})
	if s.renderHX(w, r, "why", "whyheld", d) {
		return
	}
	if code != http.StatusOK {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(code)
	}
	s.render(w, "why", "layout.html", d)
}

// Accept on a task's "why" page (#5320; trust design §7): a task whose
// text was edited after it was labelled, by someone without write access
// or who can't be identified, isn't handed out (route's
// editedafterlabel.go). Its page says who edited it, shows its text as it
// is now, marked as outside text, and gives a person with write access,
// signed in with GitHub and asked fresh, one Accept button. Accept saves
// that text as approved, under their login (the same save as a maintainer
// labelling it), records task_accepted for the timeline and the audit log,
// and answers on the same page with the task released. The button posts
// the hash of the text shown, and the text is read again on the press: a
// text that changed in between is shown again, never accepted unseen.
// Without sign-in, or without write access, there is no button, and the
// line says who can accept it.

// whyHeld is a held task's part of its page.
type whyHeld struct {
	// Line is the hold in the design's words: who edited it, and what
	// releases it.
	Line string
	// Text is the task's text now, outside text: shown escaped, as is.
	// Key is its route.TextKey, posted with Accept.
	Text, Key string
	// updated is when that text last changed, the git host's clock (its
	// updated_at), zero when the answer had none: Accept saves it with
	// the approval, so the router compares the git host's times (#5503).
	updated time.Time
	// Unread: its text can't be read now, so it can't be accepted.
	Unread bool
	// CanAccept shows Accept; Who, for everyone else, says who can.
	CanAccept bool
	Who       string
	// Error is why a press changed nothing, in plain words.
	Error string
	// Accepted is the answer to a press that released the task (or found
	// it free already): no text, no button.
	Accepted string
}

// editedHeldLine is the hold's line on the task's own page.
func editedHeldLine(by string) string {
	return strings.Replace(route.EditedAfterLabelWaits(by), "on the task's page", "on this page", 1) + "."
}

// readHold reads whether task id in repo is held as edited after it was
// labelled, with its text as it is now (read from the git host, asked with
// its ETag so an unchanged one costs nothing): nil when it isn't, or when
// it isn't a git host issue Mergepace saved a text for. An error means it
// can't be told now. A held task whose text can't be read comes back
// Unread.
func (s *Server) readHold(ctx context.Context, repo, id string) (*whyHeld, error) {
	if s.Router == nil || s.Router.TaskTexts == nil || s.GitHub == nil {
		return nil, nil
	}
	num, ok := strings.CutPrefix(id, "#")
	n, err := strconv.Atoi(num)
	if !ok || err != nil || n <= 0 || "#"+strconv.Itoa(n) != id {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(ctx, whyReadWait)
	defer cancel()
	saved, err := s.Router.TaskTexts.TaskTexts(ctx, repo, []string{id})
	if err != nil {
		return nil, err
	}
	row, ok := saved[id]
	if !ok {
		return nil, nil
	}
	owner, name, _ := strings.Cut(repo, "/")
	text, updated, err := s.GitHub.IssueText(ctx, owner, name, n)
	if err != nil {
		if !row.Held {
			return nil, err
		}
		s.Log.Warn("why page: reading a held task's text", "repo", repo, "task", id, "err", err)
		return &whyHeld{Line: editedHeldLine(row.EditedBy), Unread: true}, nil
	}
	key := route.TextKey(text)
	if !row.Held && row.Approved == key {
		return nil, nil
	}
	by := ""
	if row.Held {
		by = row.EditedBy
	}
	return &whyHeld{Line: editedHeldLine(by), Text: text, Key: key, updated: updated}, nil
}

// taskHold is the held part of task id's page for the viewer on r, nil
// when the task isn't held or that can't be told now (the timeline still
// shows).
func (s *Server) taskHold(ctx context.Context, r *http.Request, repo, id string) *whyHeld {
	h, err := s.readHold(ctx, repo, id)
	if err != nil {
		s.Log.Warn("why page: reading whether a task is held", "repo", repo, "task", id, "err", err)
		return nil
	}
	if h != nil && !h.Unread {
		h.CanAccept, h.Who = s.mayAccept(ctx, r, repo)
	}
	return h
}

// mayAccept says whether the viewer on r may press Accept (signed in with
// GitHub, with write access asked fresh) and, when not, who may.
func (s *Server) mayAccept(ctx context.Context, r *http.Request, repo string) (bool, string) {
	if s.Auth == nil {
		return false, acceptNeedsSignIn
	}
	may, _, _ := s.pageAccess(ctx, r, repo, true)
	return may, acceptNeedsWriter(repo)
}

// acceptNeedsSignIn is who may accept on a server without sign-in.
const acceptNeedsSignIn = "Accept needs sign-in with GitHub, which this server doesn't use. A maintainer re-adds the task label instead."

// acceptNeedsWriter is who may accept a task in repo.
func acceptNeedsWriter(repo string) string {
	return "Only people with write access to " + repo + " can accept it. Ask someone who has it."
}

// whyAccept is POST /r/{owner}/{name}/task/{id}: Accept. Only a person on
// the pages (not an access key), signed in, with write access asked fresh
// from the git host, and only for the text the page showed.
func (s *Server) whyAccept(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "" {
		http.Error(w, "Only a person on Mergepace's pages can accept a task: access keys and the connector can't. Open the task's page and press Accept there.", http.StatusForbidden)
		return
	}
	repo, id, ok := s.whyTaskTarget(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
	w.Header().Set("Cache-Control", "no-store")
	ctx := r.Context()
	answer := func(h *whyHeld, code int) {
		v := s.whyTaskFacts(ctx, repo, id)
		v.Held = h
		s.renderWhyCode(w, r, repo, v, code)
	}
	refuse := func(msg string, code int) {
		h := s.taskHold(ctx, r, repo, id)
		if h == nil {
			h = &whyHeld{}
		}
		h.Error = msg
		if h.Who == msg {
			h.Who = ""
		}
		answer(h, code)
	}
	if err := r.ParseForm(); err != nil {
		refuse(formTooLarge, http.StatusRequestEntityTooLarge)
		return
	}
	if s.Auth == nil {
		refuse(acceptNeedsSignIn, http.StatusForbidden)
		return
	}
	may, who, problem := s.pageAccess(ctx, r, repo, true)
	switch {
	case problem != "":
		refuse(problem, http.StatusServiceUnavailable)
		return
	case !may || who == "":
		refuse(acceptNeedsWriter(repo), http.StatusForbidden)
		return
	}
	cantRead := "Mergepace couldn't read " + id + " just now, so nothing changed. Try again in a minute."
	h, err := s.readHold(ctx, repo, id)
	switch {
	case err != nil:
		s.Log.Warn("accept: reading whether a task is held", "repo", repo, "task", id, "err", err)
		refuse(cantRead, http.StatusServiceUnavailable)
		return
	case h == nil:
		answer(&whyHeld{Accepted: id + " isn't held: Mergepace hands it out as it reads now."}, http.StatusOK)
		return
	case h.Unread || h.updated.IsZero():
		// Without the git host's time of the text, an edit right after
		// this press couldn't be told from the cached list's older read:
		// nothing is approved (fail closed, #5503).
		h.Error = cantRead
		answer(h, http.StatusServiceUnavailable)
		return
	case r.PostFormValue("text") != h.Key:
		h.CanAccept, h.Who = true, acceptNeedsWriter(repo)
		h.Error = "Its text changed since you opened this page. Read it again below, then press Accept."
		answer(h, http.StatusConflict)
		return
	}
	// at is the press (the server's clock), for the timeline; h.updated is
	// the git host's time of the text accepted, which the router compares
	// with the listed task's (#5503).
	at := s.Now()
	if err := s.Router.TaskTexts.ApproveTaskText(ctx, repo, id, h.Key, who, at, h.updated); err != nil {
		s.Log.Warn("accept: saving a task's text as approved", "repo", repo, "task", id, "err", err)
		refuse("Mergepace couldn't save that just now, so "+id+" is still held. Try again in a minute.", http.StatusServiceUnavailable)
		return
	}
	// Read back: an edit saved after this press, or one whose time is
	// later than it, keeps the task held.
	if again, err := s.readHold(ctx, repo, id); err != nil || again != nil {
		if err != nil {
			s.Log.Warn("accept: reading the task back", "repo", repo, "task", id, "err", err)
		}
		refuse("A newer edit to "+id+" came in, so it is still held. Read it again below, then press Accept.", http.StatusConflict)
		return
	}
	s.Events.Add(events.Event{At: at, Repo: repo, Kind: events.TaskAccepted, Task: id, Agent: who})
	s.Log.Info("accept: a task edited after it was labelled", "repo", repo, "task", id, "by", who)
	// The task list is read again, and an agent may be started for it.
	if wait, follow := s.Router.Changed(repo, route.Change{Tasks: true, Follow: true}); follow {
		s.kickAfter(ctx, repo, wait)
	}
	answer(&whyHeld{Accepted: "Accepted: Mergepace hands " + id + " out again, as its text reads now."}, http.StatusOK)
}

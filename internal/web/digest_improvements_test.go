package web

import (
	"context"
	"fmt"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/digest"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/route"
)

// ideaSrc is the router's source with idea issues, their comments and who
// may write.
type ideaSrc struct {
	route.Source
	mu       sync.Mutex
	issues   []github.Issue
	comments map[int][]github.Comment
	perms    map[string]string
	err      error
	listed   int
	lookups  int
}

func (s *ideaSrc) LabelledSince(_ context.Context, _, _, label string, _ time.Time) ([]github.Issue, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listed++
	if label != "idea" {
		return nil, io.ErrUnexpectedEOF
	}
	return s.issues, s.err
}

func (s *ideaSrc) IssueComments(_ context.Context, _, _ string, n int) ([]github.Comment, error) {
	return s.comments[n], nil
}

func (s *ideaSrc) LabelAdders(context.Context, string, string, int) (map[string][]string, error) {
	return nil, nil
}

func (s *ideaSrc) Permission(_ context.Context, _, _, login string) (string, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lookups++
	return s.perms[login], 1, nil
}

// askedSrc is a task source that lists the items with the question label.
// askedSrc lists refs as carrying the question label; settled are the ones
// whose question has been answered (what a code host's AskedSince says).
type askedSrc struct{ refs, settled []string }

func (askedSrc) Name() string { return "github" }

func (askedSrc) Tasks(context.Context, string) ([]route.Task, error) { return nil, nil }

func (askedSrc) Owns(string) bool { return true }

func (askedSrc) Done(context.Context, string, string) error { return nil }

func (a askedSrc) Labelled(context.Context, string, string) ([]string, error) {
	return a.refs, nil
}

func (a askedSrc) AskedSince(context.Context, string, string) ([]route.Question, error) {
	var out []route.Question
	for _, r := range a.refs {
		out = append(out, route.Question{Ref: r, Settled: slices.Contains(a.settled, r)})
	}
	return out, nil
}

// ideaDecision is a decision comment on the next issue, counting down from
// the newest: its text, the author's association and the author's login.
type ideaDecision struct{ body, assoc, login string }

// ideaDigestApp is a digest site whose clock is fixed and whose repository has
// issues 1 to 3 created an hour ago, with one decision comment on each (the first on the
// newest) and these accounts' permissions.
func ideaDigestApp(t *testing.T, perms map[string]string, decisions []ideaDecision) (app *Server, src *ideaSrc, now, at time.Time) {
	t.Helper()
	_, app, _, _, _, _ = digestSite(t)
	now = time.Date(2026, 11, 17, 20, 30, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	at = now.Add(-time.Hour)
	src = &ideaSrc{Source: app.Router.Src,
		issues:   []github.Issue{{Number: 3, CreatedAt: at}, {Number: 2, CreatedAt: at}, {Number: 1, CreatedAt: at}},
		comments: map[int][]github.Comment{}, perms: perms}
	for i, d := range decisions {
		src.comments[len(decisions)-i] = []github.Comment{ideaComment(d.body, d.assoc, d.login, at)}
	}
	app.Router.Src = src
	return app, src, now, at
}

// dayFacts is the digest's facts for the day before now, read fresh.
func dayFacts(app *Server, now time.Time) digest.Facts {
	return app.digestFacts(context.Background(), "acme/app", now.Add(-24*time.Hour), now, true, false)
}

func ideaComment(body, assoc, login string, at time.Time) github.Comment {
	c := github.Comment{Body: body, AuthorAssociation: assoc, CreatedAt: at}
	c.User.Login = login
	return c
}

// The digest's improvements count the ideas opened and the planner's
// "Accepted:" and "Not taken:" comments in its time, from accounts with
// write access only, the best two newest first; questions waiting are the
// open items with the question label; and what can't be read is named.
func TestDigestImprovementsAndQuestions(t *testing.T) {
	t.Parallel()
	_, app, _, _, _, _ := digestSite(t)
	now := time.Date(2026, 11, 17, 20, 30, 0, 0, time.UTC)
	since := now.Add(-24 * time.Hour)
	app.Now = func() time.Time { return now }
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	issue := func(n int, title string, created time.Time) github.Issue {
		return github.Issue{Number: n, Title: title, CreatedAt: created}
	}
	src := &ideaSrc{Source: app.Router.Src,
		issues: []github.Issue{
			issue(10, "newest idea", ago(time.Hour)),
			issue(9, "accepted earlier", ago(48*time.Hour)),
			issue(8, "not taken", ago(30*time.Hour)),
			issue(7, "outsider says accepted", ago(2*time.Hour)),
			issue(6, "accepted before the time", ago(50*time.Hour)),
			issue(5, "accepted late", ago(3*time.Hour)),
			{Number: 4, Title: "a pull request", CreatedAt: ago(time.Hour), PullRequest: &struct {
				URL string `json:"url"`
			}{URL: "x"}},
		},
		comments: map[int][]github.Comment{
			10: {ideaComment("Accepted: it speeds up starts", "MEMBER", "planner", ago(30*time.Minute))},
			9:  {ideaComment("accepted: cheaper", "OWNER", "planner", ago(5*time.Hour))},
			8:  {ideaComment("Not taken: too big", "", "writer", ago(4*time.Hour))},
			7:  {ideaComment("Accepted: trust me", "NONE", "outsider", ago(time.Hour)), ideaComment("Accepted: me too", "", "reader", ago(time.Hour))},
			6:  {ideaComment("Accepted: old", "MEMBER", "planner", ago(26*time.Hour))},
			5:  {ideaComment("Not taken: no", "MEMBER", "planner", ago(4*time.Hour)), ideaComment("Accepted: after all", "MEMBER", "planner", ago(3*time.Hour))},
		},
		perms: map[string]string{"writer": "write", "planner": "maintain", "reader": "read"},
	}
	app.Router.Src = src
	app.Router.TaskSources = []route.TaskSource{askedSrc{refs: []string{"#40", "#41"}, settled: []string{"#40"}}}
	f := app.digestFacts(context.Background(), "acme/app", since, now, true, false)
	im := f.Improvements
	if im == nil || slices.Contains(f.Unread, "improvements") || slices.Contains(f.Unread, "questions") {
		t.Fatalf("improvements %+v, unread %v", im, f.Unread)
	}
	if im.Ideas != 3 || im.Accepted != 3 || im.NotTaken != 1 {
		t.Errorf("ideas %d, accepted %d, not taken %d; want 3, 3, 1: %+v", im.Ideas, im.Accepted, im.NotTaken, im)
	}
	// The best are the newest accepted by the accepting comment's time
	// (#10 at 30 minutes, #5 at 3 hours), not by the list's order (#9,
	// accepted 5 hours ago, comes before #5 there).
	if got := digest.Build(f).Improvements.Best; len(got) != 2 || got[0].Number != 10 || got[1].Number != 5 {
		t.Errorf("best = %+v, want #10 then #5", got)
	}
	if f.QuestionsWaiting != 1 {
		t.Errorf("questions waiting = %d, want 1 (#40 is answered, #41 still waits)", f.QuestionsWaiting)
	}
	// A second look shortly after is reused (a page), a send reads again.
	app.digestFacts(context.Background(), "acme/app", since, now, false, false)
	if src.listed != 1 {
		t.Errorf("%d reads, want the first reused", src.listed)
	}
	app.digestFacts(context.Background(), "acme/app", since, now, true, false)
	if src.listed != 2 {
		t.Errorf("%d reads, want a fresh one for a send", src.listed)
	}
	// A read that fails is named, never taken as none.
	src.mu.Lock()
	src.err = io.ErrUnexpectedEOF
	src.mu.Unlock()
	f = app.digestFacts(context.Background(), "acme/app", since, now, true, false)
	if f.Improvements != nil || !slices.Contains(f.Unread, "improvements") || digest.Build(f).Quiet() {
		t.Errorf("unreadable: %+v unread %v", f.Improvements, f.Unread)
	}
}

// Too many changed ideas to read their comments is "unread", not a part.
func TestDigestImprovementsTooMany(t *testing.T) {
	t.Parallel()
	_, app, _, _, _, _ := digestSite(t)
	now := time.Date(2026, 11, 17, 20, 30, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	src := &ideaSrc{Source: app.Router.Src}
	for n := 1; n <= maxIdeaReads+1; n++ {
		src.issues = append(src.issues, github.Issue{Number: n, CreatedAt: now.Add(-time.Hour)})
	}
	app.Router.Src = src
	f := dayFacts(app, now)
	if f.Improvements != nil || !slices.Contains(f.Unread, "improvements") {
		t.Errorf("improvements %+v, unread %v", f.Improvements, f.Unread)
	}
}

// A source that can't list ideas leaves the line out, and says nothing
// couldn't be read.
func TestDigestImprovementsLeftOut(t *testing.T) {
	t.Parallel()
	_, app, _, _, _, _ := digestSite(t)
	now := time.Date(2026, 11, 17, 20, 30, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	app.Router.Src = struct{ route.Source }{app.Router.Src}
	f := dayFacts(app, now)
	if f.Improvements != nil || slices.Contains(f.Unread, "improvements") {
		t.Errorf("improvements %+v, unread %v", f.Improvements, f.Unread)
	}
}

// A decision comment from a contributor or an outsider counts when the
// code host says the account can write (a member with a private membership
// shows as a contributor); a reader's doesn't; and more accounts to check
// than the lookups allow is "unread", not an undercount.
func TestDigestImprovementsLooksUpEveryone(t *testing.T) {
	t.Parallel()
	app, src, now, at := ideaDigestApp(t, map[string]string{"owner": "admin", "reader": "read"}, []ideaDecision{{"Accepted: yes", "CONTRIBUTOR", "owner"}, {"Accepted: no", "CONTRIBUTOR", "reader"}, {"Not taken: later", "FIRST_TIMER", "owner"}})
	f := dayFacts(app, now)
	if im := f.Improvements; im == nil || im.Accepted != 1 || im.NotTaken != 1 {
		t.Fatalf("improvements %+v, unread %v; want 1 accepted, 1 not taken", im, f.Unread)
	}
	if src.lookups != 2 {
		t.Errorf("%d lookups, want one per account", src.lookups)
	}
	src.issues, src.comments = nil, map[int][]github.Comment{}
	for n := 1; n <= maxIdeaLookups+1; n++ {
		src.issues = append(src.issues, github.Issue{Number: n, CreatedAt: at})
		src.comments[n] = []github.Comment{ideaComment("Accepted: x", "NONE", fmt.Sprintf("user%d", n), at)}
	}
	f = app.digestFacts(context.Background(), "acme/app", now.Add(-24*time.Hour), now, true, false)
	if f.Improvements != nil || !slices.Contains(f.Unread, "improvements") {
		t.Errorf("improvements %+v, unread %v; want unread", f.Improvements, f.Unread)
	}
}

// An "Accepted:" comment from an owner, member or collaborator counts only
// after the lookup says write, maintain or admin: a member with read access
// doesn't count, and a failed lookup counts as no write access.
func TestDigestImprovementsListedNeedWrite(t *testing.T) {
	t.Parallel()
	app, src, now, _ := ideaDigestApp(t, map[string]string{"writer": "write", "reader": "read"}, []ideaDecision{{"Accepted: yes", "MEMBER", "writer"}, {"Accepted: no", "MEMBER", "reader"}, {"Accepted: unknown", "COLLABORATOR", "stranger"}})
	f := dayFacts(app, now)
	im := f.Improvements
	if im == nil || im.Accepted != 1 || len(im.Best) != 1 || im.Best[0].Number != 3 {
		t.Fatalf("improvements %+v, unread %v; want only #3 accepted", im, f.Unread)
	}
	if src.lookups != 3 {
		t.Errorf("%d lookups, want one per account", src.lookups)
	}
}

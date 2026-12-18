package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/route"
)

// Status-only CI (Jenkins, Buildkite) and other CI's check runs on the
// default branch make main_red / main_green like workflow runs do.
func TestNoteMainCheck(t *testing.T) {
	t.Parallel()

	store, _ := lease.Open("")
	h := &mainHost{merged: map[string]int{}}
	s := &Server{
		Router: &route.Router{Src: h, Leases: store, Config: config.Default()},
		Events: &events.Log{},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	sha := "abcdef0123456789"
	status := func(id int64, state, ctx string, branch string) *statusEvent {
		st := &statusEvent{ID: id, SHA: sha, State: state, Context: ctx, CreatedAt: time.Date(2026, 11, 8, 1, int(id), 0, 0, time.UTC)}
		st.Branches = append(st.Branches, struct {
			Name   string `json:"name"`
			Commit struct {
				SHA string `json:"sha"`
			} `json:"commit"`
		}{Name: branch})
		st.Branches[0].Commit.SHA = sha
		return st
	}
	kinds := func() []string {
		var out []string
		for _, e := range s.Events.Recent("acme/app", 10) {
			out = append(out, e.Kind)
		}
		return out
	}
	idle := s.mainFollowing().Wait // followMain runs in the background
	wait := func(n int) {
		t.Helper()
		idle()
		if got := len(kinds()); got != n {
			t.Fatalf("events %v; want %d", kinds(), n)
		}
	}

	s.noteMainCheck("status", "", "acme/app", "main", nil, status(1, "pending", "ci/jenkins", "main"))
	s.noteMainCheck("status", "", "acme/app", "main", nil, status(2, "failure", "ci/jenkins", "feature"))
	idle()
	wait(0) // running, and not on the default branch: nothing
	s.noteMainCheck("status", "", "acme/app", "main", nil, status(3, "failure", "ci/jenkins", "main"))
	wait(1)
	if k := kinds()[0]; k != events.MainRed {
		t.Fatalf("kind %s; want main_red", k)
	}
	s.noteMainCheck("status", "", "acme/app", "main", nil, status(4, "success", "ci/jenkins", "main"))
	wait(2)
	if k := kinds()[0]; k != events.MainGreen {
		t.Fatalf("kind %s; want main_green", k)
	}

	// Check runs: another CI's count; Actions' own and Mergepace's don't.
	cr := func(id int64, name, concl, branch, app string) *checkEvent {
		c := &checkEvent{ID: id, Name: name, Conclusion: concl, HeadSHA: sha}
		c.CheckSuite = &checkEvent{HeadBranch: branch}
		if app != "" {
			c.App = &struct {
				ID   int64  `json:"id"`
				Slug string `json:"slug"`
			}{Slug: app}
		}
		return c
	}
	s.mainHeads().note("acme/app", sha) // pushed to main
	s.noteMainCheck("check_run", "completed", "acme/app", "main", cr(10, "build", "failure", "main", "github-actions"), nil)
	s.noteMainCheck("check_run", "completed", "acme/app", "main", cr(11, CheckName, "failure", "main", "other"), nil)
	s.noteMainCheck("check_run", "completed", "acme/app", "main", cr(12, "build", "failure", "feature", "buildkite"), nil)
	idle()
	wait(2)
	s.noteMainCheck("check_run", "completed", "acme/app", "main", cr(13, "build", "failure", "main", "buildkite"), nil)
	wait(3)
	if k := kinds()[0]; k != events.MainRed {
		t.Fatalf("kind %s; want main_red", k)
	}
}

// mainHeadFiles is a code host whose default branch is main at head, or
// fails to read with err.
type mainHeadFiles struct {
	mu    sync.Mutex
	head  string
	err   error
	reads atomic.Int32
}

func (f *mainHeadFiles) DefaultHead(context.Context, string, string) (string, string, error) {
	f.reads.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	return "main", f.head, f.err
}

// set changes the head and the error the code host answers with.
func (f *mainHeadFiles) set(head string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.head, f.err = head, err
}

func (f *mainHeadFiles) ReadFile(context.Context, string, string, string, string) ([]byte, bool, error) {
	return nil, false, nil
}

// #1656: another CI's check run counts for main only when its commit is
// main's head (pushed, or read) or a recent one: a fork's check run on a
// branch also called main, one listing pull requests or from another
// repository, and one whose head can't be read change nothing.
func TestNoteMainCheckOnlyOnMainsCommits(t *testing.T) {
	t.Parallel()

	const first = "aaaa000000000001"
	files := &mainHeadFiles{head: first}
	store, _ := lease.Open("")
	s := &Server{
		Router:    &route.Router{Src: &mainHost{merged: map[string]int{}}, Leases: store, Config: config.Default()},
		Events:    &events.Log{},
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		RepoFiles: files,
	}
	kinds := func() []string {
		var out []string
		for _, e := range s.Events.Recent("acme/app", 10) {
			out = append(out, e.Kind)
		}
		return out
	}
	settle := s.mainFollowing().Wait // followMain runs in the background
	id := int64(0)
	run := func(sha, concl string, edit func(c *checkEvent)) {
		t.Helper()
		id++
		c := &checkEvent{ID: id, Name: "build", Conclusion: concl, HeadSHA: sha,
			StartedAt: time.Date(2026, 11, 8, 1, int(id), 0, 0, time.UTC)}
		c.CheckSuite = &checkEvent{HeadBranch: "main", HeadSHA: sha}
		c.App = &struct {
			ID   int64  `json:"id"`
			Slug string `json:"slug"`
		}{Slug: "buildkite"}
		if edit != nil {
			edit(c)
		}
		s.noteMainCheck("check_run", "completed", "acme/app", "main", c, nil)
		settle()
	}
	// A fork's suite, as GitHub may send it: its branch is called main,
	// its commit isn't main's.
	var fork checkEvent
	if err := json.Unmarshal([]byte(`{"id":1,"name":"build","status":"completed","conclusion":"failure",
		"head_sha":"f0f0f0f0f0f0f0f0","started_at":"2026-11-08T01:00:00Z","app":{"id":99,"slug":"buildkite"},
		"check_suite":{"head_branch":"main","head_sha":"f0f0f0f0f0f0f0f0","pull_requests":[]},"pull_requests":[]}`), &fork); err != nil {
		t.Fatal(err)
	}
	s.noteMainCheck("check_run", "completed", "acme/app", "main", &fork, nil)
	settle()
	if k := kinds(); len(k) != 0 {
		t.Fatalf("a fork's check run on its own main changed main: %v", k)
	}
	// Listing pull requests (on the run or its suite), or from another
	// repository: not even read.
	reads := files.reads.Load()
	var listed checkEvent
	if err := json.Unmarshal([]byte(`{"pull_requests":[{"number":4,"url":"https://api.github.com/repos/acme/app/pulls/4"}]}`), &listed); err != nil {
		t.Fatal(err)
	}
	run(first, "failure", func(c *checkEvent) { c.PullRequests = listed.PullRequests })
	run(first, "failure", func(c *checkEvent) { c.CheckSuite.PullRequests = listed.PullRequests })
	run(first, "failure", func(c *checkEvent) {
		c.CheckSuite.HeadRepository = &struct {
			FullName string `json:"full_name"`
		}{"mallory/app"}
	})
	if k := kinds(); len(k) != 0 || files.reads.Load() != reads {
		t.Fatalf("pull requests or another repository: events %v, reads %d", k, files.reads.Load()-reads)
	}
	// main's head, read from the code host: it counts, and the next check
	// run on it needs no read.
	run(first, "failure", nil)
	if k := kinds(); len(k) != 1 || k[0] != events.MainRed {
		t.Fatalf("main's head: %v, want [main_red]", k)
	}
	reads = files.reads.Load()
	run(first, "success", nil)
	if k := kinds(); len(k) != 2 || k[0] != events.MainGreen || files.reads.Load() != reads {
		t.Fatalf("main's head again: %v, reads %d", k, files.reads.Load()-reads)
	}
	// Main moves on (a push): a check run finishing late on the head
	// before still counts, the pushed one counts without a read.
	s.mainHeads().note("acme/app", "bbbb000000000002")
	files.set("bbbb000000000002", nil)
	run("aaaa000000000001", "failure", nil)
	if k := kinds(); len(k) != 3 || k[0] != events.MainRed {
		t.Fatalf("a recent head: %v, want main_red", k)
	}
	run("bbbb000000000002", "success", nil)
	if k := kinds(); len(k) != 4 || k[0] != events.MainGreen {
		t.Fatalf("the pushed head: %v, want main_green", k)
	}
	// A commit that isn't main's, and one when the head can't be read,
	// count as nothing.
	run("cccc000000000003", "failure", nil)
	files.set("bbbb000000000002", errors.New("code host down"))
	run("dddd000000000004", "failure", nil)
	if k := kinds(); len(k) != 4 {
		t.Fatalf("a commit not on main changed it: %v", k)
	}
	// #1701: a pull request from the default branch itself (main into
	// release) lists main's commit: it counts. One from a fork's main
	// doesn't.
	files.set("bbbb000000000002", nil)
	var fromMain, fromForkMain checkEvent
	if err := json.Unmarshal([]byte(`{"pull_requests":[{"number":5,"url":"https://api.github.com/repos/acme/app/pulls/5",
		"head":{"ref":"main","repo":{"url":"https://api.github.com/repos/acme/app"}},"base":{"ref":"release","repo":{"url":"https://api.github.com/repos/acme/app"}}}]}`), &fromMain); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(`{"pull_requests":[{"number":6,"url":"https://api.github.com/repos/acme/app/pulls/6",
		"head":{"ref":"main","repo":{"url":"https://api.github.com/repos/mallory/app"}},"base":{"ref":"main","repo":{"url":"https://api.github.com/repos/acme/app"}}}]}`), &fromForkMain); err != nil {
		t.Fatal(err)
	}
	run("bbbb000000000002", "failure", func(c *checkEvent) { c.PullRequests = fromForkMain.PullRequests })
	if k := kinds(); len(k) != 4 {
		t.Fatalf("a fork's main's pull request changed main: %v", k)
	}
	run("bbbb000000000002", "failure", func(c *checkEvent) {
		c.PullRequests = fromMain.PullRequests
		c.CheckSuite.PullRequests = fromMain.PullRequests
	})
	if k := kinds(); len(k) != 5 || k[0] != events.MainRed {
		t.Fatalf("a pull request from main: %v, want main_red", k)
	}
}

// #1701: a commit read not to be main's head is remembered for a while, so
// its other check runs need no read; a push of it makes it main's.
func TestOnMainRemembersCommitsNotOnMain(t *testing.T) {
	t.Parallel()

	files := &mainHeadFiles{head: "aaaa000000000001"}
	now := time.Date(2026, 11, 13, 1, 0, 0, 0, time.UTC)
	s := &Server{Log: slog.New(slog.NewTextHandler(io.Discard, nil)), RepoFiles: files, Now: func() time.Time { return now }}
	ctx := context.Background()
	if s.onMain(ctx, "acme/app", "main", "cccc000000000003") || files.reads.Load() != 1 {
		t.Fatalf("first look: reads %d", files.reads.Load())
	}
	if s.onMain(ctx, "acme/app", "main", "CCCC000000000003") || files.reads.Load() != 1 {
		t.Fatalf("a commit known not on main was read again: reads %d", files.reads.Load())
	}
	now = now.Add(mainNotFor)
	if s.onMain(ctx, "acme/app", "main", "cccc000000000003") || files.reads.Load() != 2 {
		t.Fatalf("after %s: reads %d, want 2", mainNotFor, files.reads.Load())
	}
	s.mainHeads().note("acme/app", "cccc000000000003") // pushed to main
	if !s.onMain(ctx, "acme/app", "main", "cccc000000000003") || files.reads.Load() != 2 {
		t.Fatalf("a pushed commit: reads %d", files.reads.Load())
	}
}

// #1701: one repository's head reads at the same time share one request.
func TestReadHeadShared(t *testing.T) {
	t.Parallel()
	synctest.Test(t, testReadHeadShared)
}

func testReadHeadShared(t *testing.T) {

	h := &recentHeads{}
	entered, release := make(chan struct{}), make(chan struct{})
	first := make(chan string, 1)
	go func() {
		_, head, _ := h.readHead(context.Background(), "acme/app", func(context.Context) (string, string, error) {
			close(entered)
			<-release
			return "main", "aaaa", nil
		})
		first <- head
	}()
	<-entered // the first read is under way
	var wg sync.WaitGroup
	heads := make([]string, 5)
	for i := range heads {
		wg.Go(func() {
			_, heads[i], _ = h.readHead(context.Background(), "Acme/App", func(context.Context) (string, string, error) {
				t.Error("a second read while one was under way")
				return "", "", nil
			})
		})
	}
	synctest.Wait() // every reader is waiting on the first read
	h.mu.Lock()
	waiting := h.reads["acme/app"].waiting
	h.mu.Unlock()
	if waiting != len(heads) {
		t.Fatalf("%d readers wait on the first read, want %d", waiting, len(heads))
	}
	// Another repository reads on its own.
	if _, head, _ := h.readHead(context.Background(), "acme/other", func(context.Context) (string, string, error) { return "main", "bbbb", nil }); head != "bbbb" {
		t.Fatalf("another repository read %q", head)
	}
	close(release)
	wg.Wait()
	if got := <-first; got != "aaaa" {
		t.Fatalf("first read %q", got)
	}
	for _, head := range heads {
		if head != "aaaa" {
			t.Fatalf("shared reads %v", heads)
		}
	}
	// A waiter whose own time runs out stops waiting.
	entered2, release2 := make(chan struct{}), make(chan struct{})
	go h.readHead(context.Background(), "acme/app", func(context.Context) (string, string, error) {
		close(entered2)
		<-release2
		return "main", "cccc", nil
	})
	<-entered2
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := h.readHead(ctx, "acme/app", nil); err == nil {
		t.Fatal("a cancelled waiter got no error")
	}
	close(release2)
}

// #1656: a push to the default branch is remembered as its head; a push
// to another branch isn't.
func TestPushNotesMainHead(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	for _, b := range []struct{ ref, after string }{{"refs/heads/main", "1111aaaa"}, {"refs/heads/main", "2222bbbb"}, {"refs/heads/feature", "3333cccc"}} {
		body := `{"ref":"` + b.ref + `","after":"` + b.after + `","repository":{"full_name":"acme/app","default_branch":"main"}}`
		if code := deliver(t, srv.URL, "push", body, sign("s3cret", body)); code != http.StatusNoContent {
			t.Fatalf("push %s: %d", b.after, code)
		}
	}
	h := app.mainHeads()
	if !h.has("Acme/App", "1111AAAA") || !h.has("acme/app", "2222bbbb") || h.has("acme/app", "3333cccc") {
		t.Fatalf("heads %v", h.repos)
	}
	// #1701: a forced push to main takes the heads before it off main.
	body := `{"ref":"refs/heads/main","after":"4444dddd","forced":true,"repository":{"full_name":"acme/app","default_branch":"main"}}`
	if code := deliver(t, srv.URL, "push", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("forced push: %d", code)
	}
	if h.has("acme/app", "1111aaaa") || h.has("acme/app", "2222bbbb") || !h.has("acme/app", "4444dddd") {
		t.Fatalf("after a forced push, heads %v", h.repos)
	}
}

// The recent heads are bounded: per repository and in repositories.
func TestRecentHeadsBounded(t *testing.T) {
	t.Parallel()

	h := &recentHeads{}
	now := time.Date(2026, 11, 13, 1, 0, 0, 0, time.UTC)
	for i := range mainNotKept + 5 {
		h.noteNotMain("acme/app", fmt.Sprintf("%040x", 1000+i), now)
	}
	if n := len(h.not["acme/app"]); n != mainNotKept || h.notMain("acme/app", fmt.Sprintf("%040x", 1000), now) || !h.notMain("acme/app", fmt.Sprintf("%040x", 1000+mainNotKept+4), now) {
		t.Fatalf("kept %d commits not on main", n)
	}
	for i := range mainHeadsKept + 5 {
		h.note("acme/app", fmt.Sprintf("%040x", i+1))
	}
	if n := len(h.repos["acme/app"]); n != mainHeadsKept || h.has("acme/app", fmt.Sprintf("%040x", 1)) || !h.has("acme/app", fmt.Sprintf("%040x", mainHeadsKept+5)) {
		t.Fatalf("kept %d heads", n)
	}
	for i := range mainHeadsRepos + 3 {
		h.note(fmt.Sprintf("acme/r%d", i), "abc1")
	}
	if len(h.repos) != mainHeadsRepos || len(h.order) != mainHeadsRepos || h.has("acme/app", fmt.Sprintf("%040x", mainHeadsKept+5)) || len(h.not) != 0 {
		t.Fatalf("holds %d repositories", len(h.repos))
	}
	h.note("acme/app", "0000000000000000") // a deleted branch's "after"
	if h.has("acme/app", "0000000000000000") {
		t.Fatal("a zero commit was kept")
	}
}

// The route package's copy of Mergepace's own check name must match the
// one the check is posted under.
func TestOwnCheckName(t *testing.T) {
	t.Parallel()

	if route.OwnCheck != CheckName {
		t.Errorf("route.OwnCheck = %q, CheckName = %q: they must match", route.OwnCheck, CheckName)
	}
}

func TestStatusForParsesOnlyStatusEvents(t *testing.T) {
	t.Parallel()

	body := []byte(`{"context":"ci/build","state":"success"}`)
	if statusFor("push", body) != nil {
		t.Error("a push event was parsed as a status")
	}
	if st := statusFor("status", body); st == nil || st.Context != "ci/build" {
		t.Errorf("status event not parsed: %+v", st)
	}
}

// mainCheckRig is a server for the check-run ordering tests, with helpers to
// deliver a check run and to read the events it made.
func mainCheckRig(t *testing.T) (deliver func(id int64, concl string, created, started time.Time), kinds func() []string) {
	t.Helper()
	store, _ := lease.Open("")
	s := &Server{
		Router: &route.Router{Src: &mainHost{merged: map[string]int{}}, Leases: store, Config: config.Default()},
		Events: &events.Log{},
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	deliver = func(id int64, concl string, created, started time.Time) {
		c := &checkEvent{ID: id, Name: "build", Conclusion: concl, HeadSHA: "abcdef0123456789", CreatedAt: created, StartedAt: started}
		c.CheckSuite = &checkEvent{HeadBranch: "main"}
		s.mainHeads().note("acme/app", c.HeadSHA) // pushed to main
		c.App = &struct {
			ID   int64  `json:"id"`
			Slug string `json:"slug"`
		}{Slug: "buildkite"}
		s.noteMainCheck("check_run", "completed", "acme/app", "main", c, nil)
		s.mainFollowing().Wait() // followMain runs in the background
	}
	kinds = func() []string {
		var out []string
		for _, e := range s.Events.Recent("acme/app", 10) {
			out = append(out, e.Kind)
		}
		return out
	}
	return deliver, kinds
}

// Check runs are ordered by started_at: a re-run that started later is newer
// even when it was created earlier.
func TestMainCheckOrdersByStartedAt(t *testing.T) {
	t.Parallel()

	deliver, kinds := mainCheckRig(t)
	t0 := time.Date(2026, 11, 8, 1, 0, 0, 0, time.UTC)
	deliver(1, "failure", t0.Add(3*time.Hour), t0)
	if k := kinds(); len(k) != 1 || k[0] != events.MainRed {
		t.Fatalf("events %v; want [main_red]", k)
	}
	// Created earlier, started later: newer by started_at, so main is green.
	deliver(2, "success", t0.Add(time.Hour), t0.Add(2*time.Hour))
	if k := kinds(); len(k) != 2 || k[0] != events.MainGreen {
		t.Fatalf("events %v; want main_green newest (started_at ignored?)", k)
	}
}

// Without started_at, created_at orders the runs: a late delivery of an older
// run changes nothing.
func TestMainCheckFallsBackToCreatedAt(t *testing.T) {
	t.Parallel()

	deliver, kinds := mainCheckRig(t)
	t0 := time.Date(2026, 11, 8, 1, 0, 0, 0, time.UTC)
	deliver(1, "failure", t0.Add(time.Hour), time.Time{})
	if k := kinds(); len(k) != 1 || k[0] != events.MainRed {
		t.Fatalf("events %v; want [main_red]", k)
	}
	deliver(2, "success", t0, time.Time{}) // older, delivered late
	if k := kinds(); len(k) != 1 {
		t.Fatalf("events %v; the older run must not change main", k)
	}
	deliver(3, "success", t0.Add(2*time.Hour), time.Time{})
	if k := kinds(); len(k) != 2 || k[0] != events.MainGreen {
		t.Fatalf("events %v; want main_green newest", k)
	}
}

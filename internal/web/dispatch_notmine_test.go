package web

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/route"
)

func TestMarkNotMine(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.WriteString(w, `{}`)
	}))
	defer gh.Close()
	app := newWebTest(t, withGitHub(gh)).App
	calls.Store(0)

	job := func(tests ...string) []dispatch.FailedJob { return []dispatch.FailedJob{{Name: "test", Tests: tests}} }
	pr := func(n int, tests ...string) dispatch.CIFailure {
		return dispatch.CIFailure{PR: n, Head: "h", Task: "#1", Failed: job(tests...)}
	}
	mark := func(f dispatch.RepoFacts, i int) string {
		return app.markNotMine("acme/app", f, 0)[i].NotMine
	}

	t.Run("main red", func(t *testing.T) {
		f := dispatch.RepoFacts{MainRed: true, MainFailed: job("TestA"), CIFailing: []dispatch.CIFailure{pr(1, "TestA")}}
		if got := mark(f, 0); got != string(route.NotMineMainBroken) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("three other heads", func(t *testing.T) {
		f := dispatch.RepoFacts{CIFailing: []dispatch.CIFailure{pr(1, "TestA"), pr(2, "TestA"), pr(3, "TestA"), pr(4, "TestA")}}
		if got := mark(f, 0); got != string(route.NotMineShared) {
			t.Errorf("got %q", got)
		}
		f.CIFailing = f.CIFailing[:3] // only two others
		if got := mark(f, 0); got != "" {
			t.Errorf("two others: got %q", got)
		}
	})
	t.Run("known flaky", func(t *testing.T) {
		f := dispatch.RepoFacts{Flaky: []dispatch.FlakyKnown{{Job: "test", Tests: []string{"TestA"}}}, CIFailing: []dispatch.CIFailure{pr(1, "TestA")}}
		if got := mark(f, 0); got != string(route.NotMineFlaky) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("cancelled or lost runner", func(t *testing.T) {
		app.noteCI("acme/app", 1, "h", cleanupMark{kind: noRunner})
		f := dispatch.RepoFacts{CIFailing: []dispatch.CIFailure{{PR: 1, Head: "h", Task: "#1"}}}
		if got := mark(f, 0); got != string(route.NotMineUnfinished) {
			t.Errorf("got %q", got)
		}
	})
	t.Run("one failed test not covered, or unread, stays its own", func(t *testing.T) {
		f := dispatch.RepoFacts{MainRed: true, MainFailed: job("TestA"), CIFailing: []dispatch.CIFailure{pr(2, "TestA", "TestB")}}
		if got := mark(f, 0); got != "" {
			t.Errorf("uncovered test: got %q", got)
		}
		f = dispatch.RepoFacts{MainRed: true, CIFailing: []dispatch.CIFailure{pr(2, "TestA")}}
		if got := mark(f, 0); got != "" {
			t.Errorf("main unread: got %q", got)
		}
		f = dispatch.RepoFacts{MainRed: true, MainFailed: job("TestA"), CIFailing: []dispatch.CIFailure{{PR: 3, Head: "zz", Task: "#1"}}}
		if got := mark(f, 0); got != "" {
			t.Errorf("failing tests unread: got %q", got)
		}
	})
	t.Run("fix-main pull request is never marked", func(t *testing.T) {
		c := pr(1, "TestA")
		c.FixMain = true
		f := dispatch.RepoFacts{MainRed: true, MainFailed: job("TestA"), CIFailing: []dispatch.CIFailure{c}}
		if got := mark(f, 0); got != "" {
			t.Errorf("got %q", got)
		}
	})
	if n := calls.Load(); n != 0 {
		t.Errorf("%d reads of the code host, want none", n)
	}
}

func TestNotMineOtherPRsSetting(t *testing.T) {
	t.Parallel()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) }))
	defer gh.Close()
	app := newWebTest(t, withGitHub(gh)).App
	ctx := context.Background()
	if got := app.notMineOtherPRs(ctx, "acme/app"); got != 3 {
		t.Errorf("no repository files: got %d, want 3", got)
	}
	app.RepoFiles = fakeRepoFiles{file: "ci:\n  not_mine_other_prs: 2\n", found: true}
	if got := app.notMineOtherPRs(ctx, "acme/two"); got != 2 {
		t.Errorf("repository file with 2: got %d", got)
	}
	app.RepoFiles = fakeRepoFiles{file: "ci:\n  not_mine_other_prs: 1\n", found: true}
	if got := app.notMineOtherPRs(ctx, "acme/one"); got != 3 {
		t.Errorf("repository file with 1: got %d, want 3", got)
	}

	// The same facts: two other heads fail the same test. With 2 the
	// failure is shared, with the default 3 it is the pull request's own.
	job := []dispatch.FailedJob{{Name: "test", Tests: []string{"TestA"}}}
	f := dispatch.RepoFacts{CIFailing: []dispatch.CIFailure{
		{PR: 1, Head: "h", Task: "#1", Failed: job},
		{PR: 2, Head: "h", Task: "#2", Failed: job},
		{PR: 3, Head: "h", Task: "#3", Failed: job},
	}}
	if got := app.markNotMine("acme/app", f, app.notMineOtherPRs(ctx, "acme/two"))[0].NotMine; got != string(route.NotMineShared) {
		t.Errorf("with 2: got %q", got)
	}
	if got := app.markNotMine("acme/app", f, app.notMineOtherPRs(ctx, "acme/one"))[0].NotMine; got != "" {
		t.Errorf("with 3: got %q", got)
	}
}

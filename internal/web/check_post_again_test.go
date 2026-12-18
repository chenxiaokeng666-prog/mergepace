package web

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/setupcheck"
)

// "I accepted it, check again" on the refused check's card posts the check
// now: only a post GitHub takes turns the refusal off, on every copy.
func TestCheckPostAgainClearsOnlyWhenPosted(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	app, h, db := refusedSetup(t)
	if status, problem := app.checkPostAgain(ctx, "acme/app"); status != http.StatusUnprocessableEntity || problem == "" {
		t.Fatalf("still refused: %d %q, want 422 with what to do", status, problem)
	}
	stillRefused(t, app, db)

	h.mu.Lock()
	h.refuse = false // the permission was accepted
	h.mu.Unlock()
	if status, problem := app.checkPostAgain(ctx, "acme/app"); status != 0 {
		t.Fatalf("accepted: %d %q", status, problem)
	}
	if app.checkOff("acme/app") {
		t.Fatal("accepted: checks still off")
	}
	other := &setupcheck.Runner{Saved: db}
	if got := other.Noted("acme/app").Posted(); got != setupcheck.Yes {
		t.Fatalf("another copy reads %v, want Yes", got)
	}
}

// With no open pull request to post on, nothing shows GitHub takes the
// check: the refusal stands (fail closed).
func TestCheckPostAgainWithoutPullRequestKeepsRefusal(t *testing.T) {
	t.Parallel()

	app, h, db := refusedSetup(t)
	h.mu.Lock()
	h.refuse = false
	h.mu.Unlock()
	none := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/app/pulls" {
			io.WriteString(w, `[]`)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(none.Close)
	app.GitHub.BaseURL = none.URL
	if status, problem := app.checkPostAgain(context.Background(), "acme/app"); status != http.StatusUnprocessableEntity || problem == "" {
		t.Fatalf("no pull request: %d %q, want 422 with what to do", status, problem)
	}
	stillRefused(t, app, db)
}

// "Check again" on the other cards (the Administration permission, the
// status issue) is the plain one, which leaves the check's refusal alone:
// only the refused check's card posts the check.
func TestOnlyRefusedCheckCardPostsCheck(t *testing.T) {
	t.Parallel()

	r := setupcheck.Row{Key: setupcheck.KeyRequired, State: setupcheck.Problem, Problem: string(setupcheck.RequirePermission)}
	var plain bool
	for _, l := range cardActions("https://github.com", "acme/app", "", r, setupCan{Edit: true, Require: true}) {
		if l.Action == "/r/acme/app/setup/"+setupCheckPost {
			t.Fatalf("the Administration card posts the check: %+v", l)
		}
		plain = plain || l.Action == "/r/acme/app/setup/"+setupCheck
	}
	if !plain {
		t.Fatal("the Administration card has no check again")
	}
}

// The refused check's card offers "check again" to those who may edit, so
// the person who accepted the permission can clear it.
func TestRefusedCheckCardChecksAgain(t *testing.T) {
	t.Parallel()

	r := setupcheck.Row{Key: setupcheck.KeyPostCheck, State: setupcheck.Problem, Problem: "checks_refused"}
	has := func(links []setupLink) bool {
		for _, l := range links {
			if l.Action == "/r/acme/app/setup/"+setupCheckPost {
				return true
			}
		}
		return false
	}
	if !has(cardActions("https://github.com", "acme/app", "", r, setupCan{Edit: true})) {
		t.Fatal("no check again for an editor")
	}
	if has(cardActions("https://github.com", "acme/app", "", r, setupCan{})) {
		t.Fatal("check again offered to someone who can't edit")
	}
}

// "Check again" posts the check under the same locks as the queue worker:
// while this copy (q.running) or another copy (LockChecks) is checking the
// only open pull request, it posts nothing and the refusal stands.
func TestCheckPostAgainWaitsForRunningCheck(t *testing.T) {
	t.Parallel()

	t.Run("this copy", func(t *testing.T) {
		app, h, db := refusedSetup(t)
		h.mu.Lock()
		h.refuse = false
		before := len(h.posted)
		h.mu.Unlock()
		q := app.queue()
		q.mu.Lock()
		q.running[checkKey("acme/app", 42)] = true
		q.mu.Unlock()
		if status, _ := app.checkPostAgain(context.Background(), "acme/app"); status == 0 {
			t.Fatal("posted while the pull request was being checked")
		}
		h.mu.Lock()
		after := len(h.posted)
		h.mu.Unlock()
		if after != before {
			t.Fatalf("posted %d checks, want none", after-before)
		}
		stillRefused(t, app, db)
		q.mu.Lock()
		running := q.running[checkKey("acme/app", 42)]
		q.mu.Unlock()
		if !running {
			t.Fatal("check again cleared the other check's running mark")
		}
	})
	t.Run("another copy", func(t *testing.T) {
		app, h, db := refusedSetup(t)
		h.mu.Lock()
		h.refuse = false
		before := len(h.posted)
		h.mu.Unlock()
		f := &fakeCheckLock{busy: true}
		app.LockChecks(f.lock)
		if status, _ := app.checkPostAgain(context.Background(), "acme/app"); status == 0 {
			t.Fatal("posted while another copy was checking the pull request")
		}
		h.mu.Lock()
		after := len(h.posted)
		h.mu.Unlock()
		if after != before {
			t.Fatalf("posted %d checks, want none", after-before)
		}
		stillRefused(t, app, db)
		if asked, _ := f.counts(); asked == 0 {
			t.Fatal("check again didn't ask for the check lock")
		}

		f.set(false, nil) // the other copy is done
		if status, problem := app.checkPostAgain(context.Background(), "acme/app"); status != 0 {
			t.Fatalf("lock free: %d %q", status, problem)
		}
		if asked, unlocked := f.counts(); unlocked != 1 || asked < 2 {
			t.Fatalf("lock asked %d, unlocked %d; want the lock taken and let go once", asked, unlocked)
		}
		q := app.queue()
		q.mu.Lock()
		running := q.running[checkKey("acme/app", 42)]
		q.mu.Unlock()
		if running {
			t.Fatal("running mark left behind")
		}
	})
}

// "Check again" posts only: no merge runs inside the person's request. The
// queue's next check of the pull request (the post's queueRepoChecks)
// merges what the rules allow, as before.
func TestPostCheckNowPostsOnly(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	if how := app.postCheckNow(context.Background(), "acme/app", 42); how != checkPostOK {
		t.Fatalf("posted: %v, want checkPostOK", how)
	}
	if got := lastPosted(h); got == "" {
		t.Fatal("nothing posted")
	}
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged inside check again: %v", got)
	}
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 1 || got[0] != "PUT squash abc123" {
		t.Fatalf("the queue's check: merges %v, want one at the decided commit", got)
	}
}

// "Check again" end to end: checkPostAgain posts the check and merges
// nothing inside the person's request; the queue (queueRepoChecks after
// the post that worked) then merges what the rules allow, at the decided
// commit (#1316).
func TestCheckPostAgainMergesFromQueue(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	app.Setup = &setupcheck.Runner{Saved: &notedSaved{}, Now: app.Now}
	h.mu.Lock()
	h.refuse = true
	h.mu.Unlock()
	if wait := app.runCheck(context.Background(), "acme/app", 42, 0); wait != checkOffFor {
		t.Fatalf("refused: wait %v, want %v", wait, checkOffFor)
	}
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged while the check was refused: %v", got)
	}
	h.mu.Lock()
	h.refuse = false // the permission was accepted
	h.mu.Unlock()
	app.CheckDelay = time.Millisecond
	app.NoStartupChecks = true

	if status, problem := app.checkPostAgain(context.Background(), "acme/app"); status != 0 {
		t.Fatalf("check again: %d %q", status, problem)
	}
	if got := merges(h); len(got) != 0 {
		t.Fatalf("merged inside check again: %v", got)
	}
	// The queue starts only now, so the order doesn't depend on how fast the
	// request finished.
	startChecks(t, app)
	waitUntil(t, "the queue's merge", func() bool { return len(merges(h)) > 0 })
	if got := merges(h); len(got) != 1 || got[0] != "PUT squash abc123" {
		t.Fatalf("the queue's check: merges %v, want one at the decided commit", got)
	}
}

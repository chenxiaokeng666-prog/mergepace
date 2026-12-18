package web

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A repository that doesn't allow merge commits gets the next method; a
// pull request GitHub won't merge isn't tried again at once.
func TestMergepaceMergesFallsBackAndBacksOff(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	h.mu.Lock()
	h.noMerge = "squash"
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); !reflect.DeepEqual(got, []string{"PUT squash abc123", "PUT merge abc123"}) {
		t.Fatalf("fallback: %v", got)
	}

	app, h = approvedSite(t, true)
	h.mu.Lock()
	h.mergeErr = http.StatusMethodNotAllowed // not mergeable (conflicts)
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	app.forgetPosted("acme/app", 42)
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); !reflect.DeepEqual(got, []string{"PUT squash abc123"}) {
		t.Fatalf("not mergeable, tried again: %v", got)
	}

	// A GitHub hiccup is tried again with the next check.
	app, h = approvedSite(t, true)
	h.mu.Lock()
	h.mergeErr = http.StatusBadGateway
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 2 {
		t.Fatalf("after a hiccup: %v", got)
	}
}

// The first "not mergeable" answer for a commit queues a check a minute
// ahead (mergeSoon), when none is queued.
func TestMergepaceMergesRetryQueuesACheck(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	now := time.Now()
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.mergeErr = http.StatusMethodNotAllowed // "Pull Request is not mergeable"
	h.mu.Unlock()
	ans := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123", CI: "passing", Decision: mergeAnswerAllowed(), byAgent: true, changesKnown: true, tasks: []string{"claude/x"}}
	// With no check queued, the retry queues one a minute ahead.
	app.mergeAllowed(context.Background(), ans)
	q := app.queue()
	q.mu.Lock()
	queued, ok := q.due[checkKey("acme/app", 42)]
	q.mu.Unlock()
	if !ok || !queued.at.Equal(now.Add(mergeSoon)) {
		t.Fatalf("retry check: queued %v at %v, want at %v", ok, queued.at, now.Add(mergeSoon))
	}
	if got := merges(h); len(got) != 1 {
		t.Fatalf("first try: %v", got)
	}
}

// A check already queued sooner than the "not mergeable" retry isn't
// pushed back to it.
func TestMergepaceMergesRetryKeepsAnEarlierCheck(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	now := time.Now()
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.mergeErr = http.StatusMethodNotAllowed
	h.mu.Unlock()
	ans := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123", CI: "passing", Decision: mergeAnswerAllowed(), byAgent: true, changesKnown: true, tasks: []string{"claude/x"}}
	early := now.Add(10 * time.Second)
	app.schedule(checkJob{repo: "acme/app", pr: 42, at: early})
	app.mergeAllowed(context.Background(), ans)
	q := app.queue()
	q.mu.Lock()
	queued := q.due[checkKey("acme/app", 42)]
	q.mu.Unlock()
	if !queued.at.Equal(early) {
		t.Fatalf("the queued check moved from %v to %v", early, queued.at)
	}
}

// Right after a push GitHub often answers "not mergeable" for a moment:
// the first such refusal of a commit is tried again after a minute; a
// second one waits the full mergeRetryAfter.
func TestMergepaceMergesRetriesSoonOnceThenWaits(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	now := time.Now()
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.mergeErr = http.StatusMethodNotAllowed
	h.mu.Unlock()
	ans := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123", CI: "passing", Decision: mergeAnswerAllowed(), byAgent: true, changesKnown: true, tasks: []string{"claude/x"}}
	app.mergeAllowed(context.Background(), ans)
	now = now.Add(30 * time.Second)
	app.mergeAllowed(context.Background(), ans) // too soon
	if got := merges(h); len(got) != 1 {
		t.Fatalf("after 30 s: %v", got)
	}
	now = now.Add(31 * time.Second)
	app.mergeAllowed(context.Background(), ans) // a minute later: tried again
	if got := merges(h); len(got) != 2 {
		t.Fatalf("after a minute: %v", got)
	}
	now = now.Add(2 * time.Minute)
	app.mergeAllowed(context.Background(), ans) // refused twice: the full wait
	if got := merges(h); len(got) != 2 {
		t.Fatalf("second refusal retried soon: %v", got)
	}
	now = now.Add(mergeRetryAfter)
	app.mergeAllowed(context.Background(), ans)
	if got := merges(h); len(got) != 3 {
		t.Fatalf("after the full wait: %v", got)
	}
}

// After GitHub refused a commit, a check that comes during the wait says
// until when it waits and queues a check for then, so the merge isn't
// left for the next event; the refusal itself queues nothing more, so a
// refusal that lasts isn't tried over and over.
func TestMergepaceMergesWaitQueuesTheNextTry(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	now := time.Now()
	app.Now = func() time.Time { return now }
	h.mu.Lock()
	h.mergeErr = http.StatusConflict
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if at := queuedAt(app); !at.IsZero() {
		t.Fatalf("the refusal queued a check at %v", at)
	}
	if l := heldLine(t, app); !strings.Contains(l, "GitHub didn't merge this commit when Mergepace tried") {
		t.Fatalf("after the refusal: %q", l)
	}
	h.mu.Lock()
	h.mergeErr = 0
	h.mu.Unlock()
	now = now.Add(2 * time.Minute)
	app.runCheck(context.Background(), "acme/app", 42, 0) // an event during the wait
	until := now.Add(mergeRetryAfter - 2*time.Minute)
	if at := queuedAt(app); !at.Equal(until) {
		t.Fatalf("queued at %v, want %v", at, until)
	}
	if l := heldLine(t, app); !strings.Contains(l, "tries again from "+sinceText(until, now)) {
		t.Fatalf("during the wait: %q", l)
	}
	now = until
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := merges(h); len(got) != 2 {
		t.Fatalf("after the wait: %v", got)
	}
}

// "Base branch was modified" is a short race: the merge is tried again
// within seconds (2, 5, 10 s), not after the 10-minute wait.
func TestMergepaceMergesRetriesWhenBaseModified(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	var waits []time.Duration
	app.mergeSleep = func(d time.Duration) { waits = append(waits, d) }
	h.mu.Lock()
	h.mergeErr = http.StatusMethodNotAllowed
	h.mergeMsg = "Base branch was modified. Review and try the merge again."
	h.mergeFails = 2
	h.mu.Unlock()
	ans := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123", CI: "passing", Decision: mergeAnswerAllowed(), byAgent: true, changesKnown: true, tasks: []string{"claude/x"}}
	app.mergeAllowed(context.Background(), ans)
	if got := merges(h); len(got) != 3 {
		t.Fatalf("merge tries: %v, want 3 (two refused, then merged)", got)
	}
	if len(waits) != 2 || waits[0] != 2*time.Second || waits[1] != 5*time.Second {
		t.Fatalf("waits: %v, want 2s then 5s", waits)
	}
}

// When every quick retry is refused too, it stops after three and the
// merge waits for the next check.
func TestMergepaceMergesGivesUpAfterQuickRetries(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	app.mergeSleep = func(time.Duration) {}
	h.mu.Lock()
	h.mergeErr = http.StatusMethodNotAllowed
	h.mergeMsg = "Base branch was modified. Review and try the merge again."
	h.mu.Unlock()
	ans := mergeAnswer{Repo: "acme/app", PR: 42, Head: "abc123", CI: "passing", Decision: mergeAnswerAllowed(), byAgent: true, changesKnown: true, tasks: []string{"claude/x"}}
	app.mergeAllowed(context.Background(), ans)
	if got := merges(h); len(got) != 4 {
		t.Fatalf("merge tries: %v, want 4 (first + 3 retries)", got)
	}
}

package web

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/approvals"
)

// #2083: when GitHub approvals are left out only because when the base
// branch changed can't be read, the refused answer says so and what to do;
// an approval that wouldn't count anyway (no write access) reads no
// timeline and says nothing about it.
func TestBaseUnreadSaysWhy(t *testing.T) {
	t.Parallel()

	tooLong := "[" + strings.TrimSuffix(strings.Repeat(`{"event":"commented"},`, 100), ",") + "]"
	cases := []struct {
		name, perm, timeline string
		allowed              bool
		why                  string // in the answer's why ("" none of these)
		reads                bool   // the timeline was read
	}{
		{"readable", "write", "", true, "", true},
		{"can't be read", "write", "500", false, baseUnreadAgainWhy, true},
		{"too long", "write", tooLong, false, baseTooLongWhy, true},
		{"no write access", "read", "500", false, "", false},
	}
	for _, c := range cases {
		srv, app, h := mergeSite(t)
		h.perm, h.comments, h.timeline = c.perm, `[]`, c.timeline
		h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"},"submitted_at":"2026-11-01T11:00:00Z"}]`
		code, out := canMerge(t, srv.URL, 42)
		if code != http.StatusOK || out["allowed"] != c.allowed {
			t.Fatalf("%s: %d %v, want allowed %v", c.name, code, out, c.allowed)
		}
		why := str(out["why"])
		for _, w := range []string{baseUnreadAgainWhy, baseTooLongWhy} {
			if strings.Contains(why, w) != (w == c.why) {
				t.Errorf("%s: why = %q, want %q in it: %v", c.name, why, w, w == c.why)
			}
		}
		// The merge rules check run says the same (#2101).
		ans, err := app.decideMerge(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		summary := app.checkRun(ans).Output.Summary
		for _, w := range []string{baseUnreadAgainWhy, baseTooLongWhy} {
			if strings.Contains(summary, w) != (w == c.why) {
				t.Errorf("%s: check run summary = %q, want %q in it: %v", c.name, summary, w, w == c.why)
			}
		}
		h.mu.Lock()
		if (h.timelineReads > 0) != c.reads {
			t.Errorf("%s: timeline read %d times, want read: %v", c.name, h.timelineReads, c.reads)
		}
		h.mu.Unlock()
	}
}

// #2101: the kept reads of when a base branch changed have their own
// bounded field on Server: at most mergeCacheMax, the old ones evicted
// first, dropped when the rules change (forgetMerge) but not with a
// decision (forgetPR), and not among the decisions.
func TestBaseReadsBounded(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	h.perm, h.comments = "write", `[]`
	h.reviews = `[{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"},"submitted_at":"2026-11-01T11:00:00Z"}]`
	if _, err := app.decideMerge(context.Background(), "acme/app", 42); err != nil {
		t.Fatal(err)
	}
	app.mu.Lock()
	_, kept := app.baseReads["acme/app#42"]
	for k := range app.merges {
		if strings.HasPrefix(k, "acme/app#42\x00b") {
			t.Errorf("a base read among the decisions: %q", k)
		}
	}
	app.mu.Unlock()
	if !kept {
		t.Fatal("the base read wasn't kept")
	}
	app.forgetPR("acme/app", 42)
	app.mu.Lock()
	_, kept = app.baseReads["acme/app#42"]
	app.mu.Unlock()
	if !kept {
		t.Fatal("dropping the decision dropped the base read")
	}
	app.forgetMerge("acme/app")
	app.mu.Lock()
	_, kept = app.baseReads["acme/app#42"]
	app.mu.Unlock()
	if kept {
		t.Fatal("the rules changed, yet the base read is kept")
	}

	var s Server
	now := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	old := &baseChangesRead{at: now.Add(-mergeCacheFor)}
	fresh := &baseChangesRead{at: now}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keepBaseRead("o/r#0", "id", old, now)
	for i := 1; i < mergeCacheMax; i++ {
		s.keepBaseRead("o/r#"+strconv.Itoa(i), "id", fresh, now)
	}
	s.keepBaseRead("o/r#1", "id", fresh, now) // replacing one evicts nothing
	if len(s.baseReads) != mergeCacheMax {
		t.Fatalf("%d kept, want %d", len(s.baseReads), mergeCacheMax)
	}
	s.keepBaseRead("o/r#new", "id", fresh, now)
	if _, ok := s.baseReads["o/r#0"]; ok || len(s.baseReads) != mergeCacheMax {
		t.Fatalf("full: the old read kept, or %d kept", len(s.baseReads))
	}
	s.keepBaseRead("o/r#newer", "id", fresh, now)
	if len(s.baseReads) != mergeCacheMax || s.baseReads["o/r#newer"].read != fresh {
		t.Fatalf("full of fresh reads: %d kept, want %d with the new one", len(s.baseReads), mergeCacheMax)
	}
}

// The timeline is read only when an approval or verdict needs it: a
// recorded approval on the current base counts without it.
func TestBaseCheckReadsNoTimelineWhenNotNeeded(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/r1", At: time.Now(), Base: "main", MakerID: 7})
	if f, err := app.prFacts(context.Background(), "acme/app", 42); err != nil || len(f.Reviewers) != 1 {
		t.Fatalf("Reviewers = %v (%v), want r1's approval", f.Reviewers, err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.timelineReads != 0 {
		t.Errorf("timeline read %d times, want none", h.timelineReads)
	}
}

// #2101: once the timeline turned out unreadable, GitHub approvals that
// need it are left out without a write-access lookup, so they don't use
// up the lookups (maxReviewerChecks) an approval through Mergepace on the
// recorded base still needs.
func TestBaseUnreadSpendsNoLookups(t *testing.T) {
	t.Parallel()

	_, app, h := mergeSite(t)
	app.AgentClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	app.KeyClaimed = func(context.Context, string, string) (bool, error) { return false, nil }
	reviews := []string{`{"state":"APPROVED","commit_id":"abc123","user":{"login":"lead"},"author_association":"MEMBER","submitted_at":"2026-11-01T11:00:00Z"}`}
	for i := range maxReviewerChecks + 2 {
		reviews = append(reviews, fmt.Sprintf(`{"state":"APPROVED","commit_id":"abc123","user":{"login":"w%02d"},"author_association":"MEMBER","submitted_at":"2026-11-01T11:00:00Z"}`, i))
	}
	h.perm, h.comments, h.timeline = "write", `[]`, "500"
	h.reviews = "[" + strings.Join(reviews, ",") + "]"
	app.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 42, SHA: "abc123", Agent: "rev/r1", At: time.Now(), Base: "main", MakerID: 7})
	f, err := app.prFacts(context.Background(), "acme/app", 42)
	if err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	lookups := append([]string(nil), h.lookups...)
	h.mu.Unlock()
	for _, l := range lookups {
		if strings.HasPrefix(l, "w") {
			t.Errorf("looked up %s, whose approval is left out for its base anyway: %v", l, lookups)
			break
		}
	}
	if f.Approvals != 0 || len(f.Reviewers) != 1 || !strings.Contains(f.Reviewers[0], "rev/r1") {
		t.Errorf("Approvals = %d, Reviewers = %v; want only r1's approval through Mergepace", f.Approvals, f.Reviewers)
	}
}

// #2271: the one "base changed since" answer. A change at or after the time
// counts (GitHub's whole seconds: the same second too), one up to skew
// before it counts as well, and a timeline that couldn't be read gives the
// answer its caller asked for.
func TestBaseChangedAfter(t *testing.T) {
	t.Parallel()

	at := time.Date(2026, 11, 1, 12, 0, 30, 500, time.UTC)
	sec := func(d time.Duration) []time.Time { return []time.Time{at.Truncate(time.Second).Add(d)} }
	for _, c := range []struct {
		name    string
		changes []time.Time
		known   bool
		skew    time.Duration
		unknown bool
		want    bool
	}{
		{"after", sec(time.Minute), true, 0, false, true},
		{"the same second", sec(0), true, 0, false, true},
		{"before, no skew", sec(-time.Second), true, 0, false, false},
		{"before, within skew", sec(-time.Minute), true, 2 * time.Minute, false, true},
		{"before, past skew", sec(-time.Hour), true, 2 * time.Minute, false, false},
		{"never changed", nil, true, 0, true, false},
		{"unread, strict yes", nil, false, 0, true, true},
		{"unread, strict no", sec(time.Minute), false, 0, false, false},
	} {
		if got := baseChangedAfter(c.changes, c.known, at, c.skew, c.unknown); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

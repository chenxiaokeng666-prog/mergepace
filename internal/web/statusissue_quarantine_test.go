package web

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/route"
)

// dayHost is a fakeFlakyHost that remembers when it last got a comment,
// so "active since" follows the test's fake clock.
type dayHost struct {
	*fakeFlakyHost
	mu2  sync.Mutex
	last time.Time
	now  func() time.Time
}

func (d *dayHost) AddComment(ctx context.Context, o, n string, num int, body string) error {
	d.mu2.Lock()
	d.last = d.now()
	d.mu2.Unlock()
	return d.fakeFlakyHost.AddComment(ctx, o, n, num, body)
}

func (d *dayHost) ActiveSince(_ context.Context, _, _ string, _ int, since time.Time) (bool, error) {
	d.mu2.Lock()
	defer d.mu2.Unlock()
	return !d.last.IsZero() && !d.last.Before(since), nil
}

// #4061: a quarantined test's failure on main is written on its flaky
// issue with the commit and the run, at most once a day.
func TestQuarantinedFailureCommentsOnceADay(t *testing.T) {
	t.Parallel()
	base := newFakeFlakyHost()
	base.issues["Flaky test: TestRace"], base.open[7] = 7, true
	now := time.Date(2026, 11, 18, 12, 0, 0, 0, time.UTC)
	host := &dayHost{fakeFlakyHost: base, now: func() time.Time { return now }}
	s := flakyServer(config.FlakyIssuesLines, nil)
	s.StatusIssues = host
	s.Now = func() time.Time { return now }
	f := route.QuarantinedFailure{Test: "TestRace", Issue: 7, SHA: "0123456789abcdef", RunID: 42}
	ctx := context.Background()

	s.writeQuarantinedFailure(ctx, "acme/app", f)
	if got := base.took(); got != "comment 7" {
		t.Fatalf("first failure wrote %q, want one comment", got)
	}
	if b := base.bodies[len(base.bodies)-1]; !strings.Contains(b, "0123456789ab") || !strings.Contains(b, "/actions/runs/42") {
		t.Fatalf("comment lacks the commit or the run: %s", b)
	}
	now = now.Add(time.Hour)
	f.SHA = "fedcba9876543210"
	s.writeQuarantinedFailure(ctx, "acme/app", f)
	if got := base.took(); got != "" {
		t.Fatalf("a second failure the same day wrote %q", got)
	}
	now = now.Add(24 * time.Hour)
	s.writeQuarantinedFailure(ctx, "acme/app", f)
	if got := base.took(); got != "comment 7" {
		t.Fatalf("a day later wrote %q, want one comment", got)
	}
	// Issue not known to the router yet: found by its title; a closed one is left alone.
	now = now.Add(48 * time.Hour)
	base.open[7] = false
	f.Issue = 0
	s.writeQuarantinedFailure(ctx, "acme/app", f)
	if got := base.took(); got != "" {
		t.Fatalf("a closed issue got %q", got)
	}
}

// With flaky.issues off, nothing is written.
func TestQuarantinedFailureNeedsFlakyIssuesOn(t *testing.T) {
	t.Parallel()
	base := newFakeFlakyHost()
	base.issues["Flaky test: TestRace"], base.open[7] = 7, true
	s := flakyServer("flaky:\n  issues: false\n", base)
	s.writeQuarantinedFailure(context.Background(), "acme/app", route.QuarantinedFailure{Test: "TestRace", Issue: 7, SHA: "0123456789abcdef"})
	if got := base.took(); got != "" {
		t.Fatalf("wrote %q with flaky.issues off", got)
	}
}

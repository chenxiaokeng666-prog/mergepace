package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/route"
)

// #1683: Stuck tells people to merge on the git host a pull request
// Mergepace doesn't merge itself, and dates one the brake holds from when
// the rules first allowed it.
func TestStuckPRsOthersMerge(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		site       func(*testing.T) *Server
		held       bool
		othersWant bool
	}{
		"merges itself":       {func(t *testing.T) *Server { a, _ := approvedSite(t, true); return a }, false, false},
		"others merge":        {func(t *testing.T) *Server { a, _ := unclaimedSite(t, true); return a }, false, true},
		"held, others merge":  {func(t *testing.T) *Server { a, _ := unclaimedSite(t, true); return a }, true, true},
		"held, merges itself": {func(t *testing.T) *Server { a, _ := approvedSite(t, true); return a }, true, false},
	} {
		app := c.site(t)
		ans, err := app.decideMerge(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatal(err)
		}
		if !ans.Allowed || ans.allowedAt.IsZero() {
			t.Fatalf("%s: decision %+v, want allowed with a date", name, ans)
		}
		if c.held { // what the merges-per-hour brake does to the kept decision
			ans.Allowed, ans.MergeWith = false, ""
		}
		app.keepAnswer(ans)
		var found bool
		for _, p := range app.stuckPRs(context.Background(), "acme/app", route.Status{InFlight: []route.InFlight{{Source: "PR #42", PR: 42}}}, nil) {
			if p.Number != 42 {
				continue
			}
			found = true
			if !p.MergeAllowed || p.OthersMerge != c.othersWant || p.AllowedSince.IsZero() {
				t.Errorf("%s: Stuck sees %+v, want allowed, others merge %v, dated", name, p, c.othersWant)
			}
		}
		if !found {
			t.Errorf("%s: pull request missing from Stuck", name)
		}
	}
}

// The same through the real brake (#1692): the cap holds the decision
// itself, so a later reordering in decideMerge that stops dating or
// keeping a held answer shows here, not only in the edited copy above.
func TestStuckPRsOthersMergeThroughTheBrake(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		site       func(*testing.T) *Server
		othersWant bool
	}{
		"held, merges itself": {func(t *testing.T) *Server { a, _ := approvedSite(t, true); return a }, false},
		"held, others merge":  {func(t *testing.T) *Server { a, _ := unclaimedSite(t, true); return a }, true},
	} {
		app := c.site(t)
		setBrake(t, app, 1, "")
		app.Events.Add(events.Event{At: time.Now().Add(-time.Minute), Repo: "acme/app", Kind: events.PRMerged, PR: 40, Detail: "agent claude/a"})
		ans, err := app.decideMerge(context.Background(), "acme/app", 42)
		if err != nil {
			t.Fatal(err)
		}
		if !ans.Allowed || ans.allowedAt.IsZero() {
			t.Fatalf("%s: decision %+v, want allowed by the rules, dated", name, ans)
		}
		if !app.holdChanges(&ans) || ans.Allowed {
			t.Fatalf("%s: the cap didn't hold %+v", name, ans)
		}
		app.keepAnswer(ans)
		var found bool
		for _, p := range app.stuckPRs(context.Background(), "acme/app", route.Status{InFlight: []route.InFlight{{Source: "PR #42", PR: 42}}}, nil) {
			if p.Number != 42 {
				continue
			}
			found = true
			if !p.MergeAllowed || p.OthersMerge != c.othersWant || p.AllowedSince.IsZero() {
				t.Errorf("%s: Stuck sees %+v, want allowed, others merge %v, dated", name, p, c.othersWant)
			}
		}
		if !found {
			t.Errorf("%s: pull request missing from Stuck", name)
		}
	}
}

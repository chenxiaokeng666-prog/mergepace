package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// "Needs no tests" counts a pull request with no check at all only once
// its head has had 15 minutes for checks to register (#3435): right after
// a push, before CI starts, it isn't allowed; 15 minutes later with still
// no check it is; when the head's age can't be read (no updated_at, or one
// in the future) it never counts.
func TestNeedsNoTestsWaitsForChecksToRegister(t *testing.T) {
	t.Parallel()

	pushed := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name    string
		updated string // the pull request's updated_at ("none" leaves it out)
		after   time.Duration
		allowed bool
	}{
		{name: "just pushed", updated: pushed.Format(time.RFC3339), after: 0},
		{name: "under 15 minutes", updated: pushed.Format(time.RFC3339), after: mergerule.NoTestsAfter - time.Second},
		{name: "15 minutes", updated: pushed.Format(time.RFC3339), after: mergerule.NoTestsAfter, allowed: true},
		{name: "a day", updated: pushed.Format(time.RFC3339), after: 24 * time.Hour, allowed: true},
		{name: "age unread", updated: "none", after: 24 * time.Hour},
		{name: "age in the future", updated: pushed.Add(time.Hour).Format(time.RFC3339), after: 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			_, app, h := mergeSite(t)
			p, _ := mergerule.Preset("tests_pass")
			p.NeedsNoTests = []string{"docs/**"}
			app.Config.Merge = p
			// The default minimum lists no folders: turn it off so the
			// repository's own rules decide.
			app.Config.Lock = config.Lock{Merge: config.MergeLock{Mode: config.LockOpen}}
			app.Settings.Base = app.Config
			now := pushed.Add(c.after)
			app.Now = func() time.Time { return now }
			h.mu.Lock()
			h.files, h.noRuns, h.prUpdated = `[{"filename":"docs/guide/a.md"}]`, true, c.updated
			h.mu.Unlock()
			ans, err := app.decideMerge(context.Background(), "acme/app", 42)
			if err != nil {
				t.Fatal(err)
			}
			if ans.CI != "none" {
				t.Fatalf("CI %q, want none", ans.CI)
			}
			if ans.Allowed != c.allowed {
				t.Fatalf("allowed=%v, want %v: %s", ans.Allowed, c.allowed, ans.Why)
			}
			if !c.allowed && !ans.WaitsForCI {
				t.Fatalf("not allowed, but it doesn't say it waits for tests: %+v", ans)
			}
		})
	}
}

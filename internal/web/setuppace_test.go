package web

import (
	"testing"
	"time"
)

// The Setup checker takes each repository's pace from the merge-check
// sweep's: 15 minutes while busy, slower as it goes quiet, stopped after a
// week, started again by an event, an agent call or a page visit (#3891).
func TestSetupPaceFollowsTheSweepsPace(t *testing.T) {
	t.Parallel()

	app, _, _ := sweepFixture(t, map[string]int{"acme/a": 0})
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { return now }
	round := app.checkRound()

	// First sight: busy.
	if every, stopped := app.SetupPace("acme/a"); stopped || every != round {
		t.Fatalf("new repository: every %v stopped %v, want %v", every, stopped, round)
	}
	for _, step := range []struct {
		quiet time.Duration
		every time.Duration
	}{
		{5 * time.Minute, round},
		{20 * time.Minute, 30 * time.Minute},
		{2 * time.Hour, time.Hour},
		{8 * time.Hour, 3 * time.Hour},
		{6 * 24 * time.Hour, 3 * time.Hour},
	} {
		now = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC).Add(step.quiet)
		if every, stopped := app.SetupPace("ACME/a"); stopped || every != max(step.every, round) {
			t.Errorf("quiet %v: every %v stopped %v, want %v", step.quiet, every, stopped, step.every)
		}
	}

	now = time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC).Add(8 * 24 * time.Hour)
	if _, stopped := app.SetupPace("acme/a"); !stopped {
		t.Fatal("a week quiet: not stopped")
	}
	// Other repositories keep their own pace.
	if _, stopped := app.SetupPace("acme/other"); stopped {
		t.Error("a repository first seen now was stopped")
	}
	for name, wake := range map[string]func(){
		"agent call or page visit": func() { app.noteRepoActive("acme/a") },
		"event":                    func() { app.queueCheck("acme/a", 1) },
	} {
		now = now.Add(8 * 24 * time.Hour)
		if _, stopped := app.SetupPace("acme/a"); !stopped {
			t.Fatalf("%s: setup: not stopped after a week", name)
		}
		wake()
		if every, stopped := app.SetupPace("acme/a"); stopped || every != round {
			t.Errorf("after %s: every %v stopped %v, want busy", name, every, stopped)
		}
	}
}

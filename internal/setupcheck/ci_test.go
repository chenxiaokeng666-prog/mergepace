package setupcheck

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	evlog "github.com/mergepace/mergepace/internal/events"
)

// Once ci_not_started has held new work for 6 hours, the tests row is a
// problem until CI moves or someone says it is fixed.
func TestCIStuckIsASetupProblem(t *testing.T) {
	f := healthy()
	f.CIStuckSince = now.Add(-7 * time.Hour)
	r := row(t, f, KeyTests)
	if r.State != Problem || r.Problem != "ci_not_started" {
		t.Fatalf("tests row %+v, want the ci_not_started problem", r)
	}
	if r.Title != "CI isn't starting on pull requests" || !strings.Contains(r.Detail, "7 hours ago") || !strings.Contains(r.Detail, "CI is fixed") {
		t.Fatalf("tests row %q / %q", r.Title, r.Detail)
	}
	if got := row(t, healthy(), KeyTests); got.State != Done {
		t.Fatalf("without it: %+v", got)
	}
}

func TestCIStuckFromEvents(t *testing.T) {
	log := &evlog.Log{}
	ev := LogEvents{Log: log}
	since := runAt.Add(-7 * time.Hour).UTC()
	if got := ev.CIStuck("acme/a"); !got.IsZero() {
		t.Fatalf("no events: %v", got)
	}
	log.Add(evlog.Event{At: runAt.Add(-2 * time.Hour), Repo: "acme/a", Kind: evlog.CIPassed, PR: 3})
	log.Add(evlog.Event{At: runAt.Add(-time.Hour), Repo: "acme/a", Kind: evlog.CIHoldEnded, Detail: since.Format(time.RFC3339)})
	if got := ev.CIStuck("acme/a"); !got.Equal(since) {
		t.Fatalf("after the hold ended: %v, want %v", got, since)
	}
	// Claims and CI events keep coming: the problem stays on the page.
	for i := range evlog.KeepPerRepo {
		log.Add(evlog.Event{At: runAt.Add(-55 * time.Minute), Repo: "acme/a", Kind: evlog.ClaimGranted, Agent: "octo/b", Task: fmt.Sprintf("#%d", i)})
	}
	if got := ev.CIStuck("acme/a"); !got.Equal(since) {
		t.Fatalf("after %d other events: %v, want %v", evlog.KeepPerRepo, got, since)
	}
	h := &fakeHost{repos: []string{"acme/a"}}
	r := &Runner{Host: h, Events: ev, Settings: fakeSettings{}, Now: func() time.Time { return runAt }}
	rows, err := r.Refresh(context.Background(), "acme/a")
	if err != nil {
		t.Fatal(err)
	}
	if rows[2].Key != KeyTests || rows[2].Problem != "ci_not_started" {
		t.Fatalf("tests row %+v", rows[2])
	}
	// Someone pressed "CI is fixed", or a run passed: no longer a problem.
	for i, kind := range []string{evlog.CIFixed, evlog.CIPassed} {
		at := runAt.Add(time.Duration(i*20-50) * time.Minute)
		log.Add(evlog.Event{At: at, Repo: "acme/a", Kind: kind})
		if got := ev.CIStuck("acme/a"); !got.IsZero() {
			t.Fatalf("after %s: %v", kind, got)
		}
		log.Add(evlog.Event{At: at.Add(10 * time.Minute), Repo: "acme/a", Kind: evlog.CIHoldEnded, Detail: since.Format(time.RFC3339)})
		if got := ev.CIStuck("acme/a"); !got.Equal(since) {
			t.Fatalf("hold ended again after %s: %v", kind, got)
		}
	}
}

// Mergepace releasing a silent start's claim isn't the agent's own call.
func TestLastAgentLeavesOutSilentStartReleases(t *testing.T) {
	log := &evlog.Log{}
	ev := LogEvents{Log: log}
	log.Add(evlog.Event{At: runAt.Add(-time.Hour), Repo: "acme/a", Kind: evlog.ClaimGranted, Agent: "octo/builder-s-1"})
	log.Add(evlog.Event{At: runAt.Add(-time.Minute), Repo: "acme/a", Kind: evlog.ClaimReleased, Agent: "octo/builder-s-1", Detail: "start_silent"})
	if a, at := ev.LastAgent("acme/a"); a != "octo/builder-s-1" || !at.Equal(runAt.Add(-time.Hour)) {
		t.Fatalf("LastAgent %q %v, want the claim an hour ago", a, at)
	}
}

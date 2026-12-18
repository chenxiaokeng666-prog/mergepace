package web

import (
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/stats"
)

func TestNotePhaseIsBounded(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	p := stats.PhaseResult{Phase: stats.PhaseHeld, LineKind: stats.LineDefault}
	for i := 1; i <= phasesMax+5; i++ {
		app.notePhase("acme/app", i, "abc123", p)
	}
	q := app.queue()
	q.mu.Lock()
	defer q.mu.Unlock()
	if n := q.phases.Len(); n > phasesMax {
		t.Fatalf("%d phases remembered, want at most %d", n, phasesMax)
	}
}

// Two decisions racing on one pull request leave the last phase remembered
// as the last pr_phase saved, so the Timeline ends on the right phase. Each
// round starts four goroutines together, each with a phase none of the
// others has (so none is deduplicated); with Events.Add after q.mu is
// released, some rounds save the events out of order and this fails.
func TestNotePhaseRaceKeepsOrder(t *testing.T) {
	t.Parallel()

	_, app, _ := mergeSite(t)
	const goroutines = 4
	for round := 0; round < 300; round++ {
		app.forgetPhase("acme/app", 42)
		start := make(chan struct{})
		var wg sync.WaitGroup
		for g := 0; g < goroutines; g++ {
			wg.Add(1)
			go func(line int) {
				defer wg.Done()
				<-start
				app.notePhase("acme/app", 42, "abc123", stats.PhaseResult{Phase: stats.PhaseReviewAgent, Line: line, LineKind: stats.LineDefault})
			}(round*10 + g)
		}
		close(start)
		wg.Wait()
		got := phaseEvents(app)
		q := app.queue()
		q.mu.Lock()
		kept, _ := q.phases.Get(checkKey("acme/app", 42))
		q.mu.Unlock()
		want := fmt.Sprintf("%s %s %d %s", kept.phase.Phase, head12(kept.head), kept.phase.Line, kept.phase.LineKind)
		if len(got) == 0 || got[len(got)-1] != want {
			t.Fatalf("round %d: saved %q, want the last to be %q (the phase remembered)", round, got, want)
		}
	}
}

// A pull request a person opened gets no pr_phase rows: the Timeline is
// for agent pull requests only.
func TestNoPhaseForPeoplesPulls(t *testing.T) {
	t.Parallel()

	srv, app, h := mergeSite(t)
	h.mu.Lock()
	h.ref, h.author = "feature/x", "alice"
	h.mu.Unlock()
	if code, _ := canMerge(t, srv.URL, 42); code != http.StatusOK {
		t.Fatalf("can merge: %d", code)
	}
	if got := phaseEvents(app); len(got) != 0 {
		t.Fatalf("a person's pull request got pr_phase rows: %v", got)
	}
	// The same pull request from an agent branch does.
	h.mu.Lock()
	h.ref, h.author = "", ""
	h.mu.Unlock()
	app.forgetPR("acme/app", 42)
	if code, _ := canMerge(t, srv.URL, 42); code != http.StatusOK {
		t.Fatalf("can merge: %d", code)
	}
	if got := phaseEvents(app); len(got) != 1 {
		t.Fatalf("an agent's pull request: %v, want one pr_phase", got)
	}
}

// With no test results on the head, the phase is tests when the repository
// had test results in the last 30 days, no_tests otherwise.
func TestPhaseTestsSeen(t *testing.T) {
	t.Parallel()

	for name, c := range map[string]struct {
		ci   string // kind of an earlier CI event, "" for none
		age  time.Duration
		want string
	}{
		"no test results": {"", 0, "no_tests"},
		"passed lately":   {events.CIPassed, 2 * time.Hour, "tests"},
		"failed lately":   {events.CIFailed, 29 * 24 * time.Hour, "tests"},
		"only long ago":   {events.CIPassed, 31 * 24 * time.Hour, "no_tests"},
	} {
		srv, app, h := mergeSite(t)
		h.mu.Lock()
		h.noRuns = true
		h.mu.Unlock()
		if c.ci != "" {
			app.Events.Add(events.Event{At: time.Now().Add(-c.age), Repo: "acme/app", Kind: c.ci, PR: 7, Detail: "ci"})
		}
		if code, _ := canMerge(t, srv.URL, 42); code != http.StatusOK {
			t.Fatalf("%s: can merge: %d", name, code)
		}
		got := phaseEvents(app)
		if len(got) != 1 || !strings.HasPrefix(got[0], c.want+" ") {
			t.Errorf("%s: %v, want %s", name, got, c.want)
		}
	}
}

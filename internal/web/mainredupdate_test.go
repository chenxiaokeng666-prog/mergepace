package web

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/settings"
)

// redGreenHost is movedBranchHost (agent pull request 1 at head h1, Full
// mode) with main red 3 hours ago and green now, and the pull requests in
// failed having had a failed CI run while main was red.
func redGreenHost(t *testing.T, change func(st *settings.Settings), failed ...int) (*dispatchHost, events.Event) {
	t.Helper()
	h := movedBranchHost(t, func(st *settings.Settings) {
		st.Mode = settings.ModeFull
		if change != nil {
			change(st)
		}
	})
	h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.MainRed, Detail: "aaaaaaaaaaaa", At: dispatchNow.Add(-3 * time.Hour)})
	for _, n := range failed {
		h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.CIFailed, PR: n, Detail: "test", At: dispatchNow.Add(-2 * time.Hour)})
	}
	green := events.Event{Repo: "acme/app", Kind: events.MainGreen, Detail: "bbbbbbbbbbbb", At: dispatchNow.Add(-time.Minute)}
	h.app.Events.Add(green)
	return h, green
}

func (h *dispatchHost) reruns() int {
	n := 0
	for _, e := range h.app.Events.Recent("acme/app", 100) {
		if e.Kind == events.PRRerunAfterMain {
			n++
		}
	}
	return n
}

func TestMainGreenUpdatesBranchOnceWithHeadCheck(t *testing.T) {
	t.Parallel()
	h, green := redGreenHost(t, nil, 1)
	h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
	if len(h.updates) != 1 || h.updates[0] != "1@h1" || h.reruns() != 1 {
		t.Fatalf("updates %v, reruns %d; want one update of 1@h1 and one event", h.updates, h.reruns())
	}
	// The same main_green again, or a copy with the same log: not again.
	h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
	if h.updateCalls() != 1 || h.reruns() != 1 {
		t.Fatalf("second pass: %d updates, %d events; want 1 and 1", h.updateCalls(), h.reruns())
	}
}

func TestMainGreenSavedEventStopsAnotherCopy(t *testing.T) {
	t.Parallel()
	h, green := redGreenHost(t, nil, 1)
	h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.PRRerunAfterMain, PR: 1, Detail: "h1", At: dispatchNow.Add(-30 * time.Second)})
	h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
	if h.updateCalls() != 0 {
		t.Fatalf("update calls: %d, want none for a head already done", h.updateCalls())
	}
}

func TestMainGreenSkipsPullRequestsThatDidNotFailWhileRed(t *testing.T) {
	t.Parallel()
	// Failed before main turned red: not this path.
	h, green := redGreenHost(t, nil)
	h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.CIFailed, PR: 1, Detail: "test", At: dispatchNow.Add(-5 * time.Hour)})
	h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
	if h.updateCalls() != 0 {
		t.Fatalf("a failure while main was green was updated: %v", h.updates)
	}
	// Failed while red, then passed or was pushed: its latest CI didn't fail.
	for _, kind := range []string{events.CIPassed, events.PRPushed} {
		h, green := redGreenHost(t, nil, 1)
		h.app.Events.Add(events.Event{Repo: "acme/app", Kind: kind, PR: 1, Detail: "x", At: dispatchNow.Add(-90 * time.Minute)})
		h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
		if h.updateCalls() != 0 {
			t.Fatalf("%s after the failure: updated %v", kind, h.updates)
		}
	}
}

// #6494: a failure that finished a few minutes before main_red was recorded
// (the pull request and main fail on the same broken main, and main's run is
// the slower one) is still brought up to date once; an older one is not.
func TestMainGreenUpdatesFailureJustBeforeMainRed(t *testing.T) {
	t.Parallel()
	h, green := redGreenHost(t, nil)
	h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.CIFailed, PR: 1, Detail: "sqlc", At: dispatchNow.Add(-3*time.Hour - 10*time.Minute)})
	h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
	if len(h.updates) != 1 || h.updates[0] != "1@h1" || h.reruns() != 1 {
		t.Fatalf("updates %v, reruns %d; want one update of 1@h1", h.updates, h.reruns())
	}
}

func TestMainGreenLeavesPeoplesPullRequestsAlone(t *testing.T) {
	t.Parallel()
	h, green := redGreenHost(t, nil, 2)
	h.set(func() {
		h.pulls = []string{`{"number":2,"state":"open","draft":false,"head":{"ref":"feature/x","sha":"p2","repo":{"full_name":"acme/app"}},"base":{"ref":"main","repo":{"full_name":"acme/app"}},"user":{"login":"person"}}`}
		h.updateStatus[2] = http.StatusAccepted
	})
	h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
	if h.updateCalls() != 0 {
		t.Fatalf("a person's pull request was updated: %v", h.updates)
	}
}

func TestMainGreenBranchUpdatesOffUpdatesNothing(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*settings.Settings){
		"off":        func(st *settings.Settings) { st.BranchUpdates = "off" },
		"watch only": func(st *settings.Settings) { st.Mode = settings.ModeWatch },
		"paused":     func(st *settings.Settings) { st.StartsPaused = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, green := redGreenHost(t, func(st *settings.Settings) {
				change(st)
			}, 1)
			if name == "watch only" {
				h.app.Settings.Update("acme/app", func(st *settings.Settings) { st.Mode = settings.ModeWatch })
			}
			h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
			if h.updateCalls() != 0 || h.reruns() != 0 {
				t.Fatalf("updated %v with %d events", h.updates, h.reruns())
			}
		})
	}
}

func TestMainGreenUpdatesAtMostTheCapPerPass(t *testing.T) {
	t.Parallel()
	h, green := redGreenHost(t, nil)
	var failed []int
	h.set(func() {
		h.pulls = nil
		for n := 1; n <= mainGreenUpdateMax+2; n++ {
			h.pulls = append(h.pulls, agentPull(n, fmt.Sprintf("h%d", n), -time.Hour))
			h.bodies[n] = "Closes #11"
			h.updateStatus[n] = http.StatusAccepted
			failed = append(failed, n)
		}
	})
	for _, n := range failed {
		h.app.Events.Add(events.Event{Repo: "acme/app", Kind: events.CIFailed, PR: n, Detail: "test", At: dispatchNow.Add(-2 * time.Hour)})
	}
	h.app.updateAfterMainGreen(context.Background(), "acme/app", green)
	if got := h.updateCalls(); got != mainGreenUpdateMax {
		t.Fatalf("updates in one pass: %d, want %d", got, mainGreenUpdateMax)
	}
}

// A pull request whose CI failed twice while main was red and once after
// it turned green counts one try, not three (#6026).
func TestCIFailuresWhileMainRedDoNotCountAsTries(t *testing.T) {
	t.Parallel()
	s := &Server{Events: &events.Log{}}
	add := func(kind string, ago time.Duration) {
		s.Events.Add(events.Event{Repo: "acme/app", Kind: kind, PR: 4, Detail: "x", At: dispatchNow.Add(-ago)})
	}
	add(events.MainRed, 5*time.Hour)
	add(events.CIFailed, 4*time.Hour)
	add(events.CIFailed, 3*time.Hour)
	add(events.MainGreen, 2*time.Hour)
	add(events.CIFailed, time.Hour)
	red, other := s.ciFailuresSincePush("acme/app", 4)
	if red != 2 || other != 1 {
		t.Fatalf("failures while main was red %d, otherwise %d; want 2 and 1", red, other)
	}
	if s.waitsForMainOnly("acme/app", 4) {
		t.Fatal("a failure after main turned green still counts: the pull request doesn't only wait for main")
	}
}

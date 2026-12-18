package web

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/settings"
)

// noFixerHost is movedBranchHost (agent pull request 1 at head h1) in
// Full mode.
func noFixerHost(t *testing.T, change func(st *settings.Settings)) *dispatchHost {
	t.Helper()
	return movedBranchHost(t, func(st *settings.Settings) {
		st.Mode = settings.ModeFull
		if change != nil {
			change(st)
		}
	})
}

func TestNoFixerBringsTheHeadUpToDateOnce(t *testing.T) {
	t.Parallel()
	h := noFixerHost(t, nil)
	h.app.updateNoFixer(context.Background(), "acme/app", []watchdogPull{{pr: 1, head: "h1"}})
	if len(h.updates) != 1 || h.updates[0] != "1@h1" {
		t.Fatalf("updates %v; want one update of 1@h1", h.updates)
	}
	// The next watchdog run sees the same finding until the new head's
	// CI: the head is not updated again.
	h.app.updateNoFixer(context.Background(), "acme/app", []watchdogPull{{pr: 1, head: "h1"}})
	if h.updateCalls() != 1 {
		t.Fatalf("update calls: %d, want 1", h.updateCalls())
	}
}

func TestNoFixerBranchUpdatesOffUpdatesNothing(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]func(*settings.Settings){
		"off":    func(st *settings.Settings) { st.BranchUpdates = "off" },
		"paused": func(st *settings.Settings) { st.StartsPaused = true },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h := noFixerHost(t, change)
			h.app.updateNoFixer(context.Background(), "acme/app", []watchdogPull{{pr: 1, head: "h1"}})
			if h.updateCalls() != 0 {
				t.Fatalf("updated %v", h.updates)
			}
		})
	}
	t.Run("watch only", func(t *testing.T) {
		t.Parallel()
		h := noFixerHost(t, nil)
		h.app.Settings.Update("acme/app", func(st *settings.Settings) { st.Mode = settings.ModeWatch })
		h.app.updateNoFixer(context.Background(), "acme/app", []watchdogPull{{pr: 1, head: "h1"}})
		if h.updateCalls() != 0 {
			t.Fatalf("updated %v", h.updates)
		}
	})
}

func TestNoFixerUpdatesAtMostTheCapPerRun(t *testing.T) {
	t.Parallel()
	h := noFixerHost(t, nil)
	var pulls []watchdogPull
	h.set(func() {
		h.pulls = nil
		for n := 1; n <= noFixerUpdateMax+2; n++ {
			head := fmt.Sprintf("h%d", n)
			h.pulls = append(h.pulls, agentPull(n, head, -time.Hour))
			h.bodies[n] = "Closes #11"
			h.updateStatus[n] = http.StatusAccepted
			pulls = append(pulls, watchdogPull{pr: n, head: head})
		}
	})
	h.app.updateNoFixer(context.Background(), "acme/app", pulls)
	if got := h.updateCalls(); got != noFixerUpdateMax {
		t.Fatalf("updates in one run: %d, want %d", got, noFixerUpdateMax)
	}
}

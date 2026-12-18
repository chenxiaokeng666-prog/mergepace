package web

import (
	"testing"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
)

// restartedMovedHost is movedBranchHost after a restart: the decision is
// kept again, but no copy remembers the fresh-base hold (#4006). main
// moved since b0 with a change in files, as compare reads it.
func restartedMovedHost(t *testing.T, files string) *dispatchHost {
	t.Helper()
	h := movedBranchHost(t, func(st *settings.Settings) { st.BranchUpdates = "on" })
	h.app.Settings.Base.BranchUpdates = "on"
	q := h.app.queue()
	q.mu.Lock()
	q.brakeLocked().freshHeld = map[string]map[int]freshHeldRec{}
	q.mu.Unlock()
	a := answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, true)
	a.base, a.baseSHA, a.dirs = "main", "b0", []string{"internal/web"}
	h.app.keepAnswer(a)
	h.set(func() {
		h.extra["/repos/acme/app/compare/h1...main"] = `{"status":"ahead","ahead_by":1,"commits":[{"sha":"c1"}],"files":[{"filename":"` + files + `"}]}`
	})
	return h
}

func (h *dispatchHost) compareReads() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.reads["compare"]
}

// After a restart a pull request held because main moved under it gets its
// branch updated: the dispatcher works the hold out again with one read
// of what changed, and reads nothing more on later runs (#4006).
func TestFreshHoldRebuiltAfterRestart(t *testing.T) {
	t.Parallel()

	h := restartedMovedHost(t, "internal/web/b.go")
	h.facts(t)
	if n := h.updateCalls(); n != 1 {
		t.Fatalf("update-branch calls: %d, want 1", n)
	}
	if _, held := h.app.freshHeldOf("acme/app", 1, "h1"); !held {
		t.Fatal("hold not kept again")
	}
	h.facts(t)
	if n := h.compareReads(); n != 1 {
		t.Fatalf("compare reads: %d, want 1", n)
	}
}

// main moved in other folders only: nothing held, nothing updated, and the
// answer is kept so the next run doesn't read again.
func TestFreshHoldNotMovedAfterRestart(t *testing.T) {
	t.Parallel()

	h := restartedMovedHost(t, "docs/other.md")
	h.facts(t)
	h.facts(t)
	if n := h.updateCalls(); n != 0 {
		t.Fatalf("update-branch calls: %d, want none", n)
	}
	if _, held := h.app.freshHeldOf("acme/app", 1, "h1"); held {
		t.Fatal("held, want not held")
	}
	if n := h.compareReads(); n != 1 {
		t.Fatalf("compare reads: %d, want 1", n)
	}
}

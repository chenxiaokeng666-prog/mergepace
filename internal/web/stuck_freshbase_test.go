package web

import (
	"context"
	"strings"
	"testing"
)

// #3822: a pull request held because main moved keeps the hold's words for
// Stuck (the same ones the check and can_merge say), and loses them when
// the hold lifts.
func TestFreshBaseHoldKeptForStuck(t *testing.T) {
	t.Parallel()

	app, h := freshSite(t, "web/other.ts") // #42 changes web/app.ts
	app.runCheck(context.Background(), "acme/app", 42, 0)
	r, ok := app.freshHeldOf("acme/app", 42, "abc123")
	if !ok || !strings.HasPrefix(r.why, "Main moved since this pull request's tests ran") ||
		!strings.HasPrefix(r.needs, "Update this branch with main") || r.since.IsZero() {
		t.Fatalf("hold: %+v (found %v)", r, ok)
	}
	if _, ok := app.freshHeldOf("acme/app", 42, "other-head"); ok {
		t.Error("a hold on another head counted")
	}
	since := r.since

	// Checked again with nothing changed: still counted from the first hold.
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if r, _ := app.freshHeldOf("acme/app", 42, "abc123"); !r.since.Equal(since) {
		t.Errorf("since moved: %v then %v", since, r.since)
	}

	// Main read as not moved in its folders: no hold left.
	h.mu.Lock()
	h.compare = ""
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if _, ok := app.freshHeldOf("acme/app", 42, "abc123"); ok {
		t.Error("the hold stayed after it lifted")
	}
}

// What changed on main can't be read yet: Stuck says to wait.
func TestFreshBaseUnreadHoldKeptForStuck(t *testing.T) {
	t.Parallel()

	app, h := approvedSite(t, true)
	h.mu.Lock()
	h.compare = "500"
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)
	r, ok := app.freshHeldOf("acme/app", 42, "abc123")
	if !ok || !strings.HasPrefix(r.needs, "Nothing to do: Mergepace reads it again") {
		t.Fatalf("hold: %+v (found %v)", r, ok)
	}
}

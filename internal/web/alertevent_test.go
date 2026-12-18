package web

import (
	"context"
	"testing"
)

// An alert webhook makes the next decision read the alerts again; until
// one comes, the kept answer serves every decision (no read each).
func TestAlertEventForgetsKeptAlerts(t *testing.T) {
	t.Parallel()
	srv, app, h := mergeSite(t)
	reads := func() int {
		h.mu.Lock()
		defer h.mu.Unlock()
		return h.alertReads
	}
	canMerge(t, srv.URL, 42)
	canMerge(t, srv.URL, 42)
	if n := reads(); n != 2 {
		t.Fatalf("two decisions made %d alert reads, want 2 (one per kind, kept)", n)
	}
	h.mu.Lock()
	h.alerts = `[{"number":1}]`
	h.mu.Unlock()
	app.noteAlertEvent(context.Background(), "push", "acme/app") // not about alerts: kept
	app.forgetMerge("acme/app")
	if _, out := canMerge(t, srv.URL, 42); out["rule_name"] == "Security alert open" {
		t.Fatalf("a push re-read the alerts: %v", out)
	}
	app.noteAlertEvent(context.Background(), "dependabot_alert", "acme/app")
	app.forgetMerge("acme/app")
	if _, out := canMerge(t, srv.URL, 42); out["rule_name"] != "Security alert open" {
		t.Fatalf("after the alert webhook: %v, want the open alert", out)
	}
	if n := reads(); n != 4 {
		t.Fatalf("%d alert reads, want 4", n)
	}
}

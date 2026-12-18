package web

import (
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// A pull request's events are stamped with the server's clock, not the
// real one (#5484).
func TestPullRequestEventsUseServerClock(t *testing.T) {
	t.Parallel()

	app, srv := boardServer(t)
	now := time.Date(2020, 3, 4, 5, 6, 7, 0, time.UTC)
	app.Now = func() time.Time { return now }

	body := `{"action":"opened","repository":{"full_name":"acme/app","default_branch":"main"},"pull_request":{"number":9,"state":"open","body":"Fixes #6","user":{"login":"octo"},"head":{"ref":"claude/settings","repo":{"full_name":"acme/app"}},"base":{"ref":"main","repo":{"full_name":"acme/app"}}}}`
	if code := deliver(t, srv.URL, "pull_request", body, sign("s3cret", body)); code != http.StatusNoContent {
		t.Fatalf("delivery: %d", code)
	}
	var found bool
	for _, e := range pendingOf(app) {
		if e.Kind == events.PROpened {
			found = true
			if !e.At.Equal(now) {
				t.Fatalf("pr_opened At = %v, want the server clock %v", e.At, now)
			}
		}
	}
	if !found {
		t.Fatal("no pr_opened event recorded")
	}
}

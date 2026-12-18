package github

import (
	"context"
	"testing"
	"time"
)

// #3121: calls GitHub counts are counted by endpoint, for the hour.
func TestHourUseCountsEndpoints(t *testing.T) {
	t.Parallel()

	clk := &safeClock{t: time.Date(2026, 11, 20, 12, 10, 0, 0, time.UTC)}
	srv := countServer(t, time.Date(2026, 11, 20, 12, 50, 0, 0, time.UTC), func() int { return 4000 })
	c := countClient(srv, clk, quiet)
	calls(t, c, "page", 3)
	u, _ := c.HourUse(context.Background(), "acme", "app")
	if u.Endpoints["GET (repository)"] != 3 {
		t.Fatalf("endpoints %v, want 3 repository reads", u.Endpoints)
	}
	clk.set(clk.now().Add(time.Hour))
	calls(t, c, "page", 1)
	if u, _ := c.HourUse(context.Background(), "acme", "app"); u.Endpoints["GET (repository)"] != 1 {
		t.Fatalf("a new hour kept the old counts: %v", u.Endpoints)
	}
}

func TestEndpointOf(t *testing.T) {
	t.Parallel()
	sha := "0123456789abcdef0123456789abcdef01234567"
	for in, want := range map[string]string{
		"/repos/o/r/pulls/12/files?per_page=100":    "pulls/*/files",
		"/repos/o/r/commits/" + sha + "/check-runs": "commits/*/check-runs",
		"/repos/o/r": "(repository)",
		"/repos/o/r/actions/runs?created=2026-11-20": "actions/runs",
		"/app/installations/7/access_tokens":         "app/installations/*/access_tokens",
		"/repos/o/r/git/trees/main":                  "git/trees/main",
	} {
		if got := endpointOf(in); got != want {
			t.Errorf("endpointOf(%q) = %q, want %q", in, got, want)
		}
	}
}

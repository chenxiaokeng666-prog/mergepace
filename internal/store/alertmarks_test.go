package store

import (
	"context"
	"testing"
	"time"
)

// Each alert webhook moves the repository's mark, by host and repository
// in any case; another repository or host stays at 0.
func TestAlertMarks(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	gen := func(host, repo string) int64 {
		t.Helper()
		g, err := db.AlertsGen(ctx, host, repo)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	if g := gen("github.com", "acme/app"); g != 0 {
		t.Fatalf("before any webhook: %d, want 0", g)
	}
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	for range 2 {
		if err := db.BumpAlertsGen(ctx, "GitHub.com", "Acme/App", now); err != nil {
			t.Fatal(err)
		}
	}
	if g := gen("github.com", "acme/app"); g != 2 {
		t.Fatalf("after two webhooks: %d, want 2", g)
	}
	if g := gen("github.com", "acme/web"); g != 0 {
		t.Fatalf("another repository: %d, want 0", g)
	}
	if g := gen("ghe.example.com", "acme/app"); g != 0 {
		t.Fatalf("another host: %d, want 0", g)
	}
}

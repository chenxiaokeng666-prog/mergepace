package store

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// StartStoppedRepos names the repositories a start with an ID was stopped
// in, and only those (#4282): not one where a start with the same ID runs
// on, and none for an ID never stopped. Its limit holds.
func TestStartStoppedRepos(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 25, 6, 0, 0, 0, time.UTC)
	for _, repo := range []string{"acme/zed", "acme/app", "acme/running"} {
		s := launcher.Start{ID: "s-00000000f4", Repo: repo, LauncherID: "l-aaaaaaaaaaaa", Role: launcher.RoleBuilder, Rule: "new_work",
			Reason: "Mergepace started you.", At: now.Add(-5 * time.Minute), Result: launcher.ResultSent}
		if err := db.AddStart(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := db.StartStoppedRepos(ctx, "s-00000000f4", 5); err != nil || len(got) != 0 {
		t.Fatalf("before any stop: %v, %v", got, err)
	}
	for _, repo := range []string{"acme/zed", "acme/app"} {
		if _, ok, err := db.StopStart(ctx, repo, "s-00000000f4", now, "octo", 7); err != nil || !ok {
			t.Fatalf("stop in %s: %v, %v", repo, ok, err)
		}
	}
	for _, c := range []struct {
		id   string
		most int
		want []string
	}{
		{"s-00000000f4", 5, []string{"acme/app", "acme/zed"}},
		{"S-00000000F4", 5, []string{"acme/app", "acme/zed"}},
		{"s-00000000f4", 1, []string{"acme/app"}},
		{"s-00000000f4", 0, nil},
		{"s-ffffffffff", 5, nil},
	} {
		got, err := db.StartStoppedRepos(ctx, c.id, c.most)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("StartStoppedRepos(%s, %d): %v, %v; want %v", c.id, c.most, got, err, c.want)
		}
	}
}

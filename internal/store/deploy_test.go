package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/deploy"
)

// The deploy fact is kept per repository (any case): saved again it is
// replaced, and every field, times left unset included, reads back.
func TestDeployFact(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	if _, found, err := db.DeployFact(ctx, "acme/app"); err != nil || found {
		t.Fatalf("nothing saved yet: %v %v", found, err)
	}
	f := deploy.Fact{Repo: "Acme/App", Branch: "main", Commit: "abc", First: t0}
	if err := db.SaveDeployFact(ctx, f); err != nil {
		t.Fatal(err)
	}
	got, found, err := db.DeployFact(ctx, "acme/app")
	if err != nil || !found || got != f {
		t.Fatalf("first save: %+v %v %v", got, found, err)
	}
	f = deploy.Fact{Repo: "Acme/App", Branch: "main", Commit: "def", Workflow: "deploy.yml", First: t0.Add(time.Hour),
		CIPassed: t0.Add(2 * time.Hour), Deployed: true, DeployedAt: t0.Add(3 * time.Hour), Environment: "production",
		URL: "https://app.example.com", LastDeploy: t0.Add(3 * time.Hour), Checked: t0.Add(4 * time.Hour), Alerted: true}
	if err := db.SaveDeployFact(ctx, f); err != nil {
		t.Fatal(err)
	}
	if got, _, err := db.DeployFact(ctx, "ACME/app"); err != nil || got != f {
		t.Fatalf("saved again: %+v %v", got, err)
	}
	if _, found, _ := db.DeployFact(ctx, "acme/other"); found {
		t.Fatal("another repository has a fact")
	}
	if err := db.SaveDeployFact(ctx, deploy.Fact{}); err == nil {
		t.Fatal("a fact without a repository was saved")
	}
}

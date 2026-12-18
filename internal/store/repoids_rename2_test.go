package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/settings"
)

func TestRenameRepoMovesCIHistory(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	st := repoSettings("acme/app", 7, now)
	st.Host, st.RepoID = "github.com", "42"
	if err := db.SaveSettings(ctx, []settings.Settings{st}); err != nil {
		t.Fatal(err)
	}
	b := CIBounds{Runs: 10, Jobs: 10}
	run := func(id int64) []CIRun { return []CIRun{{ID: id, Created: now, Updated: now, Status: "completed"}} }
	job := func(id int64) []CIJob { return []CIJob{{ID: id, RunID: 1, Created: now}} }
	// Under the old name, plus a run, job and push that the new name has
	// already (run 2 under both: no duplicate, no failure).
	for _, r := range []string{"acme/app", "neworg/app"} {
		if err := db.SaveCIRuns(ctx, "github.com", r, run(2), true, now, b); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveCIRuns(ctx, "github.com", "acme/app", run(1), true, now, b); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveCIJobs(ctx, "github.com", "acme/app", job(5), true, now, b); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveCIPush(ctx, "github.com", "acme/app", "main", "abc", now); err != nil {
		t.Fatal(err)
	}
	fact := CommitFact{API: "https://api.github.com", Repo: "acme/app", Kind: "k", Key: "sha", Body: []byte("x"), Saved: now}
	if err := db.SaveCommitFact(ctx, fact, now); err != nil {
		t.Fatal(err)
	}

	if _, err := db.RenameRepo(ctx, "github.com", "42", "neworg/app"); err != nil {
		t.Fatal(err)
	}

	runs, err := db.CIRuns(ctx, "github.com", "neworg/app", 10)
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs under the new name: %+v, %v", runs, err)
	}
	if jobs, err := db.CIJobs(ctx, "github.com", "neworg/app", []int64{1}); err != nil || len(jobs) != 1 {
		t.Fatalf("jobs under the new name: %+v, %v", jobs, err)
	}
	if sha, _, err := db.CIPush(ctx, "github.com", "neworg/app", "main"); err != nil || sha != "abc" {
		t.Fatalf("push under the new name: %q, %v", sha, err)
	}
	if r, j, err := db.CIEvents(ctx, "github.com", "neworg/app"); err != nil || r.IsZero() {
		t.Fatalf("events under the new name: %v %v, %v", r, j, err)
	}
	if _, ok, err := db.CommitFact(ctx, fact.API, "neworg/app", "k", "sha", now); err != nil || !ok {
		t.Fatalf("commit fact under the new name: %v, %v", ok, err)
	}
	// Nothing is left under the old name for a repository that takes it.
	if runs, err := db.CIRuns(ctx, "github.com", "acme/app", 10); err != nil || len(runs) != 0 {
		t.Fatalf("runs under the old name: %+v, %v", runs, err)
	}
	if jobs, err := db.CIJobs(ctx, "github.com", "acme/app", []int64{1}); err != nil || len(jobs) != 0 {
		t.Fatalf("jobs under the old name: %+v, %v", jobs, err)
	}
	if sha, _, err := db.CIPush(ctx, "github.com", "acme/app", "main"); err != nil || sha != "" {
		t.Fatalf("push under the old name: %q, %v", sha, err)
	}
	if r, j, err := db.CIEvents(ctx, "github.com", "acme/app"); err != nil || !r.IsZero() || !j.IsZero() {
		t.Fatalf("events under the old name: %v %v, %v", r, j, err)
	}
	if _, ok, err := db.CommitFact(ctx, fact.API, "acme/app", "k", "sha", now); err != nil || ok {
		t.Fatalf("commit fact under the old name: %v, %v", ok, err)
	}
}

// A rename moves the repository's references with their pins: a later save
// under the new name pins nothing again, and no row stays under the old one.
func TestRenameRepoMovesReferences(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	st := repoSettings("acme/app", 7, now)
	st.Host, st.RepoID = "github.com", "42"
	if err := db.SaveSettings(ctx, []settings.Settings{st}); err != nil {
		t.Fatal(err)
	}
	refs := []agentrules.Reference{webRef(1), webRef(2)}
	if _, err := db.SaveReferences(ctx, RefLevelRepository, "acme/app", refs, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SaveReferences(ctx, RefLevelServer, "", refs[:1], now); err != nil {
		t.Fatal(err)
	}
	old, err := db.References(ctx, RefLevelRepository, "acme/app")
	if err != nil || len(old) != 2 {
		t.Fatalf("references: %+v, %v", old, err)
	}
	// One is pinned, then a newer version is held: waiting for Accept.
	if _, _, err := db.ReadReference(ctx, old[0].ID, readAs("v1", "one"), nil, dailyNext(now), now, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.ReadReference(ctx, old[0].ID, readAs("v2", "one, changed"), nil, dailyNext(now), now, true); err != nil {
		t.Fatal(err)
	}
	// Saved again under the new name by a save that ran meanwhile.
	if _, err := db.SaveReferences(ctx, RefLevelRepository, "neworg/app", refs[:1], now); err != nil {
		t.Fatal(err)
	}

	if _, err := db.RenameRepoFrom(ctx, "github.com", "42", "neworg/app", "acme/app"); err != nil {
		t.Fatal(err)
	}
	if left, err := db.References(ctx, RefLevelRepository, "acme/app"); err != nil || len(left) != 0 {
		t.Fatalf("left under the old name: %+v, %v", left, err)
	}
	got, err := db.References(ctx, RefLevelRepository, "neworg/app")
	if err != nil || len(got) != 2 {
		t.Fatalf("under the new name: %+v, %v", got, err)
	}
	if got[0].ID != old[0].ID || got[0].Pin != "v1" || got[0].HeldPin != "v2" || got[1].ID != old[1].ID || got[0].Org != "neworg" {
		t.Errorf("pins didn't move with the rename: %+v", got)
	}
	// The next save under the new name changes nothing and pins nothing.
	if changed, err := db.SaveReferences(ctx, RefLevelRepository, "neworg/app", refs, now); err != nil || changed {
		t.Errorf("save after the rename: changed %v, %v", changed, err)
	}
	if srv, err := db.References(ctx, RefLevelServer, ""); err != nil || len(srv) != 1 {
		t.Errorf("server references: %+v, %v", srv, err)
	}
}

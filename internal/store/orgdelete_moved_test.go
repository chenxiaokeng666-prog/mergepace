package store

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// historyTables are the stages that delete a repository's history by its
// name (#4224).
var historyTables = []string{"leases", "claim_ends", "launcher_starts", "usage_assumed", "usage_reports", "usage_runs",
	"usage_tasks", "usage_daily", "usage_estimates", "stats_daily", "stats_pulls", "stats_tasks", "stats_runs",
	"stats_files", "stats_blockers", "stats_breaks", "stats_host_reviews", "replays", "events", "event_once"}

// Every history stage keeps a moved repository's rows.
func TestOrgDeleteHistoryStagesKeepMoved(t *testing.T) {
	t.Parallel()
	for _, table := range historyTables {
		found := false
		for _, st := range orgDeleteStages {
			if st.table == table {
				found = true
				if st.keep == "" {
					t.Errorf("%s deletes the history of a repository that moved out", table)
				}
			}
		}
		if !found {
			t.Errorf("%s isn't an organization deletion stage", table)
		}
	}
}

// Deleting an organization keeps the history of a repository that moved out
// of it during the deletion, and deletes every other repository's.
func TestOrgDeleteKeepsMovedRepoHistory(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	l := testLauncher(t, "l-1", "acme/app")
	l.Host, l.RepoID = "github.com", "77"
	var err error
	if l.Sealed, err = hostedTestSealer(t, orgKeysTestKey, db).SealOrg(ctx, "acme", l.ID, "s3cret"); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveLauncher(ctx, l); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"Acme/App", "acme/web"} {
		if _, err := db.pool.Exec(ctx, `INSERT INTO event_once (repo, key, at) VALUES ($1, 'k', $2)`, repo, now); err != nil {
			t.Fatal(err)
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO claim_ends (id, repo, agent, task, reason, ended_at, expires) VALUES ('c-'||$1::text, $1, 'a', '#1', 'done', $2, $2)`, repo, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.DeleteOrgBatch(ctx, now, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RenameRepo(ctx, "github.com", "77", "beta/app"); !errorsIsMoveDeleting(err) {
		t.Fatalf("the move during the deletion: %v", err)
	}
	finishOrgDelete(t, db, now)
	for _, table := range []string{"event_once", "claim_ends"} {
		rows, err := db.pool.Query(ctx, `SELECT lower(repo) FROM `+table)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for rows.Next() {
			var r string
			if err := rows.Scan(&r); err != nil {
				t.Fatal(err)
			}
			got = append(got, r)
		}
		rows.Close()
		if len(got) != 1 || got[0] != "acme/app" {
			t.Errorf("%s after the deletion: %v, want only the moved repository's", table, got)
		}
	}
}

func errorsIsMoveDeleting(err error) bool { return errors.Is(err, ErrMoveOrgDeleting) }

// historyNames lists the names, in lower case, table has rows under.
func historyNames(t *testing.T, db *DB, table string) []string {
	t.Helper()
	rows, err := db.pool.Query(context.Background(), `SELECT DISTINCT lower(repo) FROM `+table+` ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Deleting an organization keeps the history of a repository that moved
// to another organization before the deletion, under its old names (a
// rename within the organization before the move included), and deletes
// every other repository's: one still in the organization, one renamed
// within it, and an old name another repository took since (by a move,
// by being served under it, also after it was served before the move, or
// by settings saved under it) (#4246).
func TestOrgDeleteKeepsHistoryMovedBefore(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	rename := func(id, name string) {
		t.Helper()
		if _, err := db.RenameRepo(ctx, "github.com", id, name); err != nil {
			t.Fatalf("moving %s to %s: %v", id, name, err)
		}
	}
	for id, name := range map[string]string{"77": "acme/first", "78": "acme/old", "79": "acme/reused",
		"80": "acme/x", "81": "acme/served", "82": "acme/settled", "84": "acme/web",
		"85": "acme/early", "86": "acme/placed"} {
		exec(`INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id) VALUES ($1, '{}', $2, 'github.com', $3)`, name, now, id)
	}
	rename("77", "acme/app") // renamed within, then moved out
	rename("77", "beta/app") //
	rename("78", "acme/new") // renamed within, still in
	rename("79", "gamma/reused")
	rename("80", "acme/reused") // takes 79's old name
	rename("81", "delta/served")
	if _, err := db.TakeOnRepo(ctx, "acme/served", now, true); err != nil { // another repository served under 81's old name
		t.Fatal(err)
	}
	// Served under their names before they moved: 85's place stays under
	// its old name (the delivery's MoveRepo failed), 86's moved first, as
	// usual. Another repository served under either old name since takes
	// it back.
	for _, name := range []string{"acme/early", "acme/placed"} {
		if _, err := db.TakeOnRepo(ctx, name, now, true); err != nil {
			t.Fatal(err)
		}
	}
	rename("85", "zeta/early")
	if err := db.MoveRepo(ctx, "acme/placed", "zeta/placed"); err != nil {
		t.Fatal(err)
	}
	rename("86", "zeta/placed")
	for _, name := range []string{"acme/early", "acme/placed"} {
		if taken, err := db.TakeOnRepo(ctx, name, now, true); err != nil || !taken {
			t.Fatalf("taking on %s again: %v, %v", name, taken, err)
		}
	}
	rename("82", "eps/settled")
	exec(`INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id) VALUES ('acme/settled', '{}', $1, 'github.com', '83')`, now)
	names := []string{"Acme/First", "acme/app", "acme/old", "acme/new", "acme/reused", "acme/x", "acme/served", "acme/settled", "acme/web", "acme/early", "acme/placed", "other/app"}
	for _, repo := range names {
		exec(`INSERT INTO event_once (repo, key, at) VALUES ($1, 'k', $2)`, repo, now)
		exec(`INSERT INTO claim_ends (id, repo, agent, task, reason, ended_at, expires) VALUES ('c-'||$1::text, $1, 'a', '#1', 'done', $2, $2)`, repo, now)
		exec(`INSERT INTO stats_daily (repo, day, computed_at) VALUES ($1, $2::timestamptz::date, $2)`, repo, now)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	finishOrgDelete(t, db, now)
	want := []string{"acme/app", "acme/first", "other/app"}
	for _, table := range []string{"event_once", "claim_ends", "stats_daily"} {
		if got := historyNames(t, db, table); !slices.Equal(got, want) {
			t.Errorf("%s after the deletion: %v, want %v", table, got, want)
		}
	}
	// Only the old names of repositories now elsewhere are left, so a
	// later deletion of the organization keeps their history too.
	rows, err := db.pool.Query(ctx, `SELECT repo_id || ' ' || name FROM moved_old_names WHERE owner = 'acme' ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"77 acme/app", "77 acme/first"}; !slices.Equal(got, want) {
		t.Errorf("old names after the deletion: %v, want %v", got, want)
	}
}

// A rename moves a place a missed MoveRepo left under an old name, but not
// one under a name another repository has saved settings under now: that
// place is the other repository's (#4246).
func TestRenameRepoMovesLeftPlace(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	p, err := db.MakeProject(ctx, "github.com", "7", "acme", "Web", alice)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []struct{ id, name string }{{"91", "acme/left"}, {"92", "acme/kept"}} {
		if _, err := db.pool.Exec(ctx, `INSERT INTO project_repos (host, repo_id, project_id, repo_name) VALUES ('github.com', $1, $2, $3)`, r.id, p.ID, r.name); err != nil {
			t.Fatal(err)
		}
		if _, err := db.TakeOnRepo(ctx, r.name, now, true); err != nil {
			t.Fatal(err)
		}
	}
	// acme/kept is another repository's now: its settings are saved there.
	if _, err := db.pool.Exec(ctx, `INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id) VALUES ('acme/kept', '{}', $1, 'github.com', '93')`, now); err != nil {
		t.Fatal(err)
	}
	for id, name := range map[string]string{"91": "zeta/left", "92": "zeta/kept"} {
		if _, err := db.RenameRepo(ctx, "github.com", id, name); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := db.pool.Query(ctx, `SELECT repo FROM org_repos WHERE repo LIKE '%left' OR repo LIKE '%kept' ORDER BY repo`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	// acme/left's place is freed (moved to another organization: taken on
	// there the next time Mergepace serves it); acme/kept's stays.
	if want := []string{"acme/kept"}; !slices.Equal(got, want) {
		t.Errorf("places after the renames: %v, want %v", got, want)
	}
}

// A deletion over several batches deletes the history under an old name
// that settings of another repository are saved under only after the stage
// that drops such names has run (#4269), and doesn't count the old names it
// removes in the total shown.
func TestOrgDeleteDropsOldNameTakenBetweenBatches(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id) VALUES ('acme/app', '{}', $1, 'github.com', '77')`, now)
	if _, err := db.RenameRepo(ctx, "github.com", "77", "beta/app"); err != nil {
		t.Fatal(err)
	}
	for _, repo := range []string{"acme/app", "other/app"} {
		exec(`INSERT INTO event_once (repo, key, at) VALUES ($1, 'k', $2)`, repo, now)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	// The stage that drops a taken old name is the first moved_old_names one.
	dropStage := slices.IndexFunc(orgDeleteStages, func(st orgDeleteStage) bool { return st.table == "moved_old_names" })
	// Another repository is served under 77's old name just after the stage
	// ran in the last pass over the stages (the second time it runs), as the
	// first pass's stages have run before.
	runs, taken := 0, false
	o := orgBatchOpts{stageRan: func(stage int) {
		if stage != dropStage {
			return
		}
		if runs++; runs == 2 {
			taken = true
			exec(`INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id) VALUES ('acme/app', '{}', $1, 'github.com', '90')`, now)
		}
	}}
	var last OrgDelete
	for range orgDeleteBatchCap {
		d, ok, err := db.deleteOrgBatch(ctx, now, MaxOrgDeleteBatch, o)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			break
		}
		last = d
	}
	if !taken {
		t.Fatal("the deletion never got past the stage that drops taken old names")
	}
	if got, want := historyNames(t, db, "event_once"), []string{"other/app"}; !slices.Equal(got, want) {
		t.Errorf("event_once after the deletion: %v, want %v", got, want)
	}
	// Repository 90's settings and the event row were counted: no old name row was.
	if last.Done != 2 || last.Total != 2 {
		t.Errorf("deleted %d of %d, want 2 of 2 (the settings and the event row; old names aren't counted)", last.Done, last.Total)
	}
}

// A repository with nothing saved but history (no settings, launcher,
// connection, project row or access key) keeps its history when the
// organization it moved out of is deleted, when the rename gave the old
// name (RenameRepoFrom, #4268); RenameRepo alone, with no old name to go
// by, can't tell it from the organization's own. A name that isn't
// owner/name, or is the new one, is ignored.
func TestOrgDeleteKeepsHistoryOfMovedRepoWithOnlyHistory(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Millisecond)
	for _, repo := range []string{"acme/given", "acme/unknown", "acme/stays"} {
		if _, err := db.pool.Exec(ctx, `INSERT INTO event_once (repo, key, at) VALUES ($1, 'k', $2)`, repo, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.RenameRepoFrom(ctx, "github.com", "90", "beta/given", "Acme/Given"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RenameRepo(ctx, "github.com", "91", "beta/unknown"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "nowhere", "beta/ignored", "BETA/Ignored", "a b/c", "a/b/c"} {
		if _, err := db.RenameRepoFrom(ctx, "github.com", "92", "beta/ignored", bad); err != nil {
			t.Fatalf("old name %q: %v", bad, err)
		}
	}
	var names []string
	rows, err := db.pool.Query(ctx, `SELECT name FROM moved_old_names WHERE repo_id IN ('90', '92') ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	if names, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil || !slices.Equal(names, []string{"acme/given"}) {
		t.Fatalf("old names saved: %v, %v; want only acme/given", names, err)
	}
	if _, err := db.AskOrgDelete(ctx, OrgDelete{Org: "acme", Host: "github.com", OwnerID: "7", By: "octo"}, now); err != nil {
		t.Fatal(err)
	}
	for range orgDeleteBatchCap {
		if _, ok, err := db.deleteOrgBatch(ctx, now, MaxOrgDeleteBatch, orgBatchOpts{}); err != nil {
			t.Fatal(err)
		} else if !ok {
			break
		}
	}
	if got, want := historyNames(t, db, "event_once"), []string{"acme/given"}; !slices.Equal(got, want) {
		t.Errorf("event_once after the deletion: %v, want %v (the moved repository's history kept, the rest deleted)", got, want)
	}
}

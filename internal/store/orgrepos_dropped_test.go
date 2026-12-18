package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/orglimits"
)

// #1850: removing the app keeps a dropped mark any copy can read: the
// repository holds no place (on a copy older than the mark too), its
// organization isn't known for the new organizations a day, adding the app
// back or taking it on again clears the mark, and old marks are deleted.
func TestOrgReposDropped(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	db.SetOrgLimits(orglimits.ForServer(config.OrgLimits{Repositories: capOf(2), NewOrgsPerDay: capOf(1)}, false))
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	yesterday := now.Add(-24 * time.Hour)
	dropped := func(repos ...string) string {
		t.Helper()
		got, err := db.ReposDropped(ctx, repos)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range repos {
			if got[strings.ToLower(r)] {
				out = append(out, r)
			}
		}
		return strings.Join(out, ",")
	}
	// One new organization a day: solo the day before yesterday.
	if _, err := db.TakeOnRepo(ctx, "solo/x", yesterday.Add(-24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"acme/one", "acme/two"} {
		if _, err := db.TakeOnRepo(ctx, r, yesterday, false); err != nil {
			t.Fatal(err)
		}
	}
	if got := dropped("acme/one", "acme/never"); got != "" {
		t.Fatalf("dropped before any drop: %q", got)
	}
	if err := db.DropRepos(ctx, []string{"ACME/one", "acme/never", "solo/x", "not-a-repo"}); err != nil {
		t.Fatal(err)
	}
	if got := dropped("acme/one", "Acme/Never", "acme/two", "solo/x"); got != "acme/one,Acme/Never,solo/x" {
		t.Fatalf("dropped: %q", got)
	}
	// No place, here or on a copy that doesn't know the mark.
	var old int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM org_repos WHERE org = 'acme' AND freed IS NULL`).Scan(&old); err != nil || old != 1 {
		t.Fatalf("places an older copy counts: %d %v", old, err)
	}
	if held, err := db.CheckRepoAt(ctx, "acme/one", now); err != nil || held {
		t.Fatalf("dropped, check: %v %v", held, err)
	}
	if got, err := db.TakenRepos(ctx, 10); err != nil || strings.Join(got, ",") != "acme/two" {
		t.Fatalf("taken: %v %v", got, err)
	}
	// solo's only repository was dropped: solo comes back as a new
	// organization, today's only one.
	if _, err := db.TakeOnRepo(ctx, "solo/x", now, true); err != nil {
		t.Fatalf("dropped, then a delivery: %v", err)
	}
	if _, err := db.TakeOnRepo(ctx, "new/x", now, false); fullOf(err) == nil || fullOf(err).Kind != orglimits.NewOrgsPerDay {
		t.Fatalf("a second new organization today: %v", err)
	}
	if got := dropped("solo/x"); got != "" {
		t.Fatalf("taken on again, still dropped: %q", got)
	}
	// A delivery takes a dropped repository back, unlike a freed one.
	if taken, err := db.TakeOnRepo(ctx, "acme/one", now, true); err != nil || !taken {
		t.Fatalf("dropped, a delivery: %v %v", taken, err)
	}
	// Added back: the mark goes; a row not dropped stays.
	if err := db.UndropRepos(ctx, []string{"acme/never", "acme/one"}); err != nil {
		t.Fatal(err)
	}
	if got := dropped("acme/never", "acme/one"); got != "" {
		t.Fatalf("added back, still dropped: %q", got)
	}
	if held, err := db.CheckRepoAt(ctx, "acme/one", now); err != nil || !held {
		t.Fatalf("a held row was undropped away: %v %v", held, err)
	}
	// Stop using after a drop: freed, not dropped.
	if err := db.DropRepos(ctx, []string{"acme/two"}); err != nil {
		t.Fatal(err)
	}
	if err := db.FreeRepo(ctx, "acme/two", now); err != nil {
		t.Fatal(err)
	}
	if got := dropped("acme/two"); got != "" {
		t.Fatalf("freed after a drop, still dropped: %q", got)
	}
	if taken, err := db.TakeOnRepo(ctx, "acme/two", now, true); err != nil || taken {
		t.Fatalf("freed after a drop, a delivery: %v %v", taken, err)
	}
	// A drop more than droppedKept ago is deleted by the next drop.
	if err := db.DropRepos(ctx, []string{"acme/gone"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `UPDATE org_repos SET dropped = now() - interval '8 days', taken = now() - interval '8 days' WHERE repo = 'acme/gone'`); err != nil {
		t.Fatal(err)
	}
	if err := db.DropRepos(ctx, []string{"acme/other"}); err != nil {
		t.Fatal(err)
	}
	var rows int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM org_repos WHERE repo = 'acme/gone'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("an old drop kept: %d %v", rows, err)
	}
}

// #1850: a rename keeps a dropped mark under the new name; meeting a row
// that holds a place, the place wins. (Taken on an hour ago: a removal
// just after a take-on isn't trusted, #2074.)
func TestOrgReposMoveDropped(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	for _, r := range []string{"acme/a", "acme/held"} {
		if _, err := db.TakeOnRepo(ctx, r, now.Add(-time.Hour), false); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.DropRepos(ctx, []string{"acme/a", "acme/b"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MoveRepo(ctx, "acme/a", "acme/c"); err != nil {
		t.Fatal(err)
	}
	if err := db.MoveRepo(ctx, "acme/b", "acme/held"); err != nil {
		t.Fatal(err)
	}
	got, err := db.ReposDropped(ctx, []string{"acme/a", "acme/c", "acme/held"})
	if err != nil || len(got) != 1 || !got["acme/c"] {
		t.Fatalf("dropped after moves: %v %v", got, err)
	}
	if held, err := db.CheckRepoAt(ctx, "acme/held", now); err != nil || !held {
		t.Fatalf("held row met a dropped one: %v %v", held, err)
	}
}

// #2074: UndropRepos writes any number of repositories (in pages).
func TestUndropReposPaged(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	repos := make([]string, dropPage+5)
	for i := range repos {
		repos[i] = fmt.Sprintf("big/r%04d", i)
	}
	if err := db.DropRepos(ctx, repos); err != nil {
		t.Fatal(err)
	}
	if err := db.UndropRepos(ctx, repos); err != nil {
		t.Fatal(err)
	}
	got, err := db.ReposDropped(ctx, repos)
	if err != nil || len(got) != 0 {
		t.Fatalf("still dropped after an add-back: %d %v", len(got), err)
	}
}

// #2074: old dropped rows are deleted on their own (a timer calls
// DeleteOldDropped), not only by the next drop; recent ones and rows
// holding a place stay.
func TestDeleteOldDropped(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	if err := db.DropRepos(ctx, []string{"acme/old", "acme/recent"}); err != nil {
		t.Fatal(err)
	}
	if err := db.UndropRepos(ctx, []string{"acme/back"}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.TakeOnRepo(ctx, "acme/held", now.Add(-30*24*time.Hour), false); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `UPDATE org_repos SET dropped = dropped - interval '8 days', taken = taken - interval '8 days' WHERE repo IN ('acme/old', 'acme/back')`); err != nil {
		t.Fatal(err)
	}
	n, err := db.DeleteOldDropped(ctx)
	if err != nil || n != 2 {
		t.Fatalf("deleted %d %v, want 2", n, err)
	}
	rows, err := db.pool.Query(ctx, `SELECT repo FROM org_repos ORDER BY repo`)
	if err != nil {
		t.Fatal(err)
	}
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || strings.Join(left, ",") != "acme/held,acme/recent" {
		t.Fatalf("left: %v %v", left, err)
	}
}

// #2084: a dropped row goes only once both its marks (dropped and taken)
// are older than droppedKept, as when it compared the later of the two,
// and the org_repos_dropped index can find the rows (no scan of the table
// on each drop and each hour).
func TestDeleteOldDroppedMarks(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	for _, r := range []struct{ repo, taken, dropped string }{
		{"acme/both-old", "9 days", "8 days"},
		{"acme/taken-new", "1 day", "8 days"}, // a recent add-back mark
		{"acme/dropped-new", "9 days", "1 day"},
		{"acme/both-new", "2 days", "1 day"},
	} {
		if _, err := db.pool.Exec(ctx, `INSERT INTO org_repos (repo, org, taken, freed, dropped)
			VALUES ($1, 'acme', now() - $2::interval, now(), now() - $3::interval)`, r.repo, r.taken, r.dropped); err != nil {
			t.Fatal(err)
		}
	}
	// A row holding a place with an old add-back in dropped stays.
	if _, err := db.pool.Exec(ctx, `INSERT INTO org_repos (repo, org, taken, dropped)
		VALUES ('acme/held', 'acme', now() - interval '30 days', now() - interval '20 days')`); err != nil {
		t.Fatal(err)
	}
	// Dropping another one deletes the old rows too, as the timer does.
	if err := db.DropRepos(ctx, []string{"acme/new"}); err != nil {
		t.Fatal(err)
	}
	rows, err := db.pool.Query(ctx, `SELECT repo FROM org_repos ORDER BY repo`)
	if err != nil {
		t.Fatal(err)
	}
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if want := "acme/both-new,acme/dropped-new,acme/held,acme/new,acme/taken-new"; err != nil || strings.Join(left, ",") != want {
		t.Fatalf("left: %v %v, want %s", left, err, want)
	}
	if n, err := db.DeleteOldDropped(ctx); err != nil || n != 0 {
		t.Fatalf("deleted %d %v, want none left to delete", n, err)
	}

	// With scans of the table turned off, the plan uses the index as far
	// as it can.
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	rows, err = tx.Query(ctx, `EXPLAIN `+deleteOldDropped(1, ``), droppedKept.Seconds())
	if err != nil {
		t.Fatal(err)
	}
	plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	// The partial index can always be read whole; what counts is that the
	// cutoff narrows it.
	cut := false
	for _, l := range plan {
		cut = cut || strings.Contains(l, "Index Cond:") && strings.Contains(l, "(dropped <")
	}
	if !cut {
		t.Fatalf("the cutoff doesn't narrow the index:\n%s", strings.Join(plan, "\n"))
	}
}

// #2084: a row holding a place renamed onto a dropped one keeps its own
// taken (the organization's first day), and the dropped row's last mark
// stays in dropped, so a removal read before it isn't trusted.
func TestOrgReposMoveHeldOntoDropped(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx, now := context.Background(), time.Now().UTC().Truncate(time.Microsecond)
	first := now.Add(-30 * 24 * time.Hour)
	if _, err := db.TakeOnRepo(ctx, "acme/held", first, false); err != nil {
		t.Fatal(err)
	}
	// The row it lands on: an add-back mark a minute ago.
	if _, err := db.pool.Exec(ctx, `INSERT INTO org_repos (repo, org, taken, freed, dropped)
		VALUES ('acme/gone', 'acme', now() - interval '1 minute', now(), now() - interval '2 minutes')`); err != nil {
		t.Fatal(err)
	}
	var mark time.Time
	if err := db.pool.QueryRow(ctx, `SELECT taken FROM org_repos WHERE repo = 'acme/gone'`).Scan(&mark); err != nil {
		t.Fatal(err)
	}
	if err := db.MoveRepo(ctx, "acme/held", "acme/gone"); err != nil {
		t.Fatal(err)
	}
	var taken, dropped time.Time
	var freed *time.Time
	if err := db.pool.QueryRow(ctx, `SELECT taken, freed, dropped FROM org_repos WHERE repo = 'acme/gone'`).Scan(&taken, &freed, &dropped); err != nil {
		t.Fatal(err)
	}
	if !taken.Equal(first) || freed != nil || dropped.Before(mark) {
		t.Fatalf("taken %v freed %v dropped %v, want taken %v, holding a place, dropped from %v", taken, freed, dropped, first, mark)
	}
	if held, err := db.CheckRepoAt(ctx, "acme/gone", now); err != nil || !held {
		t.Fatalf("holds a place: %v %v", held, err)
	}
	// A removal now is just after that mark: not trusted.
	if err := db.DropRepos(ctx, []string{"acme/gone"}); err != nil {
		t.Fatal(err)
	}
	if got, err := db.ReposDropped(ctx, []string{"acme/gone"}); err != nil || got["acme/gone"] {
		t.Fatalf("a removal just after the add-back is trusted: %v %v", got, err)
	}
}

// #2074: a dropped row moved onto a freed one ("Stop using Mergepace"):
// the freed mark wins (a delivery doesn't take it back), and it isn't
// dropped.
func TestOrgReposMoveDroppedOntoFreed(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	if err := db.FreeRepo(ctx, "acme/freed", now); err != nil {
		t.Fatal(err)
	}
	if err := db.DropRepos(ctx, []string{"acme/a"}); err != nil {
		t.Fatal(err)
	}
	if err := db.MoveRepo(ctx, "acme/a", "acme/freed"); err != nil {
		t.Fatal(err)
	}
	got, err := db.ReposDropped(ctx, []string{"acme/a", "acme/freed"})
	if err != nil || len(got) != 0 {
		t.Fatalf("dropped after the move: %v %v", got, err)
	}
	if taken, err := db.TakeOnRepo(ctx, "acme/freed", now, true); err != nil || taken {
		t.Fatalf("a delivery took the freed row back: %v %v", taken, err)
	}
	if held, err := db.CheckRepoAt(ctx, "acme/freed", now); err != nil || held {
		t.Fatalf("the freed row holds a place: %v %v", held, err)
	}
}

package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/testdb"
)

// A waiver is kept per repository (any case), pull request, head and
// principle, read by another copy of the store (a second server copy or a
// restart), never for another head, kept once, and dropped for the pull
// request's older heads (#3741).
func TestPrincipleWaivers(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	other := openTest(t, url) // a second server copy on the same database
	ctx := context.Background()
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	read := func(d *DB, repo string, pr int, head string) []PrincipleWaiver {
		t.Helper()
		got, err := d.PrincipleWaivers(ctx, repo, pr, head)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read(db, "acme/app", 1, "aaa"); len(got) != 0 {
		t.Fatalf("waivers before any save: %+v", got)
	}
	for _, bad := range []PrincipleWaiver{
		{PR: 1, Head: "aaa", Principle: "repo:p1", At: t0},
		{Repo: "acme/app", Head: "aaa", Principle: "repo:p1", At: t0},
		{Repo: "acme/app", PR: 1, Principle: "repo:p1", At: t0},
		{Repo: "acme/app", PR: 1, Head: "aaa", At: t0},
		{Repo: "acme/app", PR: 1, Head: "aaa", Principle: "repo:p1"},
	} {
		if saved, err := db.SavePrincipleWaiver(ctx, bad); err == nil || saved {
			t.Fatalf("saved %+v", bad)
		}
	}
	w := PrincipleWaiver{Repo: "Acme/App", PR: 1, Head: "AAA", Principle: "repo:p1", ByLogin: "octo", ByID: 7, At: t0}
	if saved, err := db.SavePrincipleWaiver(ctx, w); err != nil || !saved {
		t.Fatalf("save %v %v", saved, err)
	}
	got := read(other, "acme/APP", 1, "aaa")
	if len(got) != 1 || got[0].Principle != "repo:p1" || got[0].ByLogin != "octo" || got[0].ByID != 7 || !got[0].At.Equal(t0) || got[0].Repo != "acme/app" || got[0].Head != "aaa" {
		t.Fatalf("read by another copy: %+v", got)
	}
	// The same waiver again keeps the first.
	again := w
	again.ByLogin, again.At = "hubot", t0.Add(time.Minute)
	if saved, err := other.SavePrincipleWaiver(ctx, again); err != nil || saved {
		t.Fatalf("saved twice: %v %v", saved, err)
	}
	if got := read(db, "acme/app", 1, "aaa"); len(got) != 1 || got[0].ByLogin != "octo" {
		t.Fatalf("the first waiver wasn't kept: %+v", got)
	}
	// Another head and another pull request have none.
	if got := read(db, "acme/app", 1, "bbb"); len(got) != 0 {
		t.Fatalf("another head's waivers: %+v", got)
	}
	if got := read(db, "acme/app", 2, "aaa"); len(got) != 0 {
		t.Fatalf("another pull request's waivers: %+v", got)
	}
	// A waiver on a newer head drops the older head's.
	if _, err := db.SavePrincipleWaiver(ctx, PrincipleWaiver{Repo: "acme/app", PR: 1, Head: "bbb", Principle: "repo:p2", At: t0.Add(2 * time.Minute)}); err != nil {
		t.Fatal(err)
	}
	if got := read(db, "acme/app", 1, "aaa"); len(got) != 0 {
		t.Fatalf("the older head's waivers were kept: %+v", got)
	}
	if got := read(db, "acme/app", 1, "bbb"); len(got) != 1 || got[0].Principle != "repo:p2" || got[0].ByID != 0 {
		t.Fatalf("newer head: %+v", got)
	}
}

// Past the per-repository cap the oldest waivers go; other repositories
// keep theirs.
func TestPrincipleWaiversCap(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	if _, err := db.SavePrincipleWaiver(ctx, PrincipleWaiver{Repo: "acme/other", PR: 1, Head: "x", Principle: "repo:p1", At: t0}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO principle_waivers (repo, pr, head, principle, at)
		SELECT 'acme/app', g, 'h', 'repo:p1', $1::timestamptz + g * interval '1 second' FROM generate_series(1, $2) g`, t0, maxPrincipleWaiverRows); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SavePrincipleWaiver(ctx, PrincipleWaiver{Repo: "acme/app", PR: maxPrincipleWaiverRows + 1, Head: "h", Principle: "repo:p1", At: t0.Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM principle_waivers WHERE repo = 'acme/app'`).Scan(&n); err != nil || n != maxPrincipleWaiverRows {
		t.Fatalf("rows %d %v, want %d", n, err, maxPrincipleWaiverRows)
	}
	if got, _ := db.PrincipleWaivers(ctx, "acme/app", 1, "h"); len(got) != 0 {
		t.Fatal("the oldest waiver was kept past the cap")
	}
	if got, _ := db.PrincipleWaivers(ctx, "acme/other", 1, "x"); len(got) != 1 {
		t.Fatal("another repository's waiver went")
	}
}

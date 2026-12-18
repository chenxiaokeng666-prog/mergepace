package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// Saved snapshot parts (#3698): one row per repository (any case) and
// part, read back after since; a newer read replaces an older one and
// never the other way round; a drop hides the part and refuses saves of
// reads made at or before it (with its skew); the writer deletes rows
// older than keep and past its cap; DeleteSnapshotParts takes a
// repository's rows.
func TestSnapshotParts(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	keep, most := time.Hour, 100
	write := func(parts ...SnapshotPart) {
		t.Helper()
		if err := db.WriteSnapshotParts(ctx, parts, keep, most); err != nil {
			t.Fatal(err)
		}
	}
	read := func(repo string, since time.Time) map[string]string {
		t.Helper()
		got, err := db.SnapshotParts(ctx, repo, since)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]string{}
		for _, p := range got {
			if p.Repo != "acme/app" && p.Repo != "acme/web" {
				t.Errorf("part %+v: repository not in lower case", p)
			}
			out[p.Part] = string(p.Data) + "@" + p.ReadAt.UTC().Format("15:04:05")
		}
		return out
	}
	if err := db.WriteSnapshotParts(ctx, []SnapshotPart{{Part: "pulls", ReadAt: t0, Data: []byte("x")}}, keep, most); err == nil {
		t.Fatal("saved a part naming no repository")
	}
	if err := db.WriteSnapshotParts(ctx, []SnapshotPart{{Repo: "acme/app", Part: "pulls", ReadAt: t0, Data: []byte("x")}}, 0, most); err == nil {
		t.Fatal("saved a part without a keep")
	}

	write(SnapshotPart{Repo: "Acme/App", Part: "pulls", ReadAt: t0, Data: []byte("p1")},
		SnapshotPart{Repo: "acme/app", Part: "info", ReadAt: t0, Data: []byte("i1")},
		SnapshotPart{Repo: "acme/web", Part: "info", ReadAt: t0, Data: []byte("w1")})
	if got := read("ACME/app", t0.Add(-time.Minute)); got["pulls"] != "p1@12:00:00" || got["info"] != "i1@12:00:00" || len(got) != 2 {
		t.Fatalf("saved parts = %v", got)
	}
	if got := read("acme/app", t0); len(got) != 0 {
		t.Fatalf("parts read at since came back: %v", got)
	}
	// An older read never replaces a newer one.
	write(SnapshotPart{Repo: "acme/app", Part: "pulls", ReadAt: t0.Add(-time.Second), Data: []byte("old")})
	write(SnapshotPart{Repo: "acme/app", Part: "info", ReadAt: t0.Add(time.Second), Data: []byte("i2")})
	if got := read("acme/app", t0.Add(-time.Minute)); got["pulls"] != "p1@12:00:00" || got["info"] != "i2@12:00:01" {
		t.Fatalf("after an older and a newer save: %v", got)
	}

	// A drop hides the part, and a read from before it (skew included)
	// isn't written back; a later one is.
	write(SnapshotPart{Repo: "acme/app", Part: "pulls", ReadAt: t0.Add(10 * time.Second)})
	if got := read("acme/app", t0.Add(-time.Minute)); got["pulls"] != "" {
		t.Fatalf("a dropped part came back: %v", got)
	}
	write(SnapshotPart{Repo: "acme/app", Part: "pulls", ReadAt: t0.Add(12 * time.Second), Data: []byte("stale")})
	write(SnapshotPart{Repo: "acme/app", Part: "pulls", ReadAt: t0.Add(15 * time.Second), Data: []byte("stale")})
	if got := read("acme/app", t0.Add(-time.Minute)); got["pulls"] != "" {
		t.Fatalf("a read made before the drop (or within its skew) was saved: %v", got)
	}
	write(SnapshotPart{Repo: "acme/app", Part: "pulls", ReadAt: t0.Add(16 * time.Second), Data: []byte("p2")})
	if got := read("acme/app", t0.Add(-time.Minute)); got["pulls"] != "p2@12:00:16" {
		t.Fatalf("a read after the drop: %v", got)
	}
	// A drop of a part never saved still refuses older reads.
	write(SnapshotPart{Repo: "acme/app", Part: "queue", ReadAt: t0.Add(20 * time.Second)},
		SnapshotPart{Repo: "acme/app", Part: "queue", ReadAt: t0.Add(19 * time.Second), Data: []byte("q")})
	if got := read("acme/app", t0.Add(-time.Minute)); got["queue"] != "" {
		t.Fatalf("a read before the drop of a part never saved: %v", got)
	}

	// The app removed from acme/web: its rows go, acme/app's stay.
	if err := db.DeleteSnapshotParts(ctx, []string{"ACME/web", ""}); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/web", t0.Add(-time.Minute)); len(got) != 0 {
		t.Fatalf("a removed repository's parts: %v", got)
	}
	if got := read("acme/app", t0.Add(-time.Minute)); len(got) != 2 {
		t.Fatalf("another repository's parts went too: %v", got)
	}

	// Older than keep before the newest write: deleted.
	write(SnapshotPart{Repo: "acme/web", Part: "info", ReadAt: t0.Add(keep + time.Minute), Data: []byte("w2")})
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM router_snapshots WHERE repo = 'acme/app'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("%d rows older than keep stayed", n)
	}

	// Past the cap, the oldest go.
	var parts []SnapshotPart
	for i := range 5 {
		parts = append(parts, SnapshotPart{Repo: fmt.Sprintf("acme/r%d", i), Part: "info",
			ReadAt: t0.Add(2*keep + time.Duration(i)*time.Second), Data: []byte("x")})
	}
	if err := db.WriteSnapshotParts(ctx, parts, keep, 3); err != nil {
		t.Fatal(err)
	}
	rows, err := db.pool.Query(ctx, `SELECT repo FROM router_snapshots ORDER BY repo`)
	if err != nil {
		t.Fatal(err)
	}
	var kept []string
	for rows.Next() {
		var r string
		if err := rows.Scan(&r); err != nil {
			t.Fatal(err)
		}
		kept = append(kept, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(kept) != "[acme/r2 acme/r3 acme/r4]" {
		t.Fatalf("rows past the cap: kept %v, want the newest 3", kept)
	}
}

// Each person's saved repository list (#6276): read back by its key only;
// a newer read replaces an older one and never the other way round; an
// empty list is kept (the person has none now); signing out and the
// cleanup delete it.
func TestRepoLists(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	read := func(key string) (string, bool) {
		t.Helper()
		repos, at, found, err := db.RepoList(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(repos, "@", at.UTC().Format("15:04")), found
	}
	if _, found := read("u1"); found {
		t.Fatal("a list found before any was saved")
	}
	if err := db.SaveRepoList(ctx, "u1", []string{"acme/app", "acme/web"}, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := read("u1"); got != "[acme/app acme/web]@12:00" {
		t.Errorf("saved list = %s", got)
	}
	if _, found := read("u2"); found {
		t.Error("another account reads the list")
	}
	// An older read never replaces a newer one.
	if err := db.SaveRepoList(ctx, "u1", []string{"acme/old"}, t0.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, _ := read("u1"); got != "[acme/app acme/web]@12:00" {
		t.Errorf("an older read replaced the list: %s", got)
	}
	// A newer one does, an empty one too.
	if err := db.SaveRepoList(ctx, "u1", nil, t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got, found := read("u1"); !found || got != "[]@12:01" {
		t.Errorf("after the empty read: %s, found %v", got, found)
	}
	if err := db.SaveRepoList(ctx, "", []string{"acme/app"}, t0); err == nil {
		t.Error("a list with no key saved")
	}
	if err := db.SaveRepoList(ctx, "u3", make([]string, RepoListMost+1), t0); err == nil {
		t.Error("a list over the cap saved")
	}
	if err := db.DeleteRepoList(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	if _, found := read("u1"); found {
		t.Error("the list stayed after sign-out")
	}
	if err := db.SaveRepoList(ctx, "u4", []string{"acme/app"}, t0); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveRepoList(ctx, "u5", []string{"acme/app"}, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := db.DeleteOldRepoLists(ctx, t0.Add(time.Minute)); err != nil || n != 1 {
		t.Errorf("cleanup deleted %d, %v; want 1", n, err)
	}
	if _, found := read("u5"); !found {
		t.Error("the cleanup deleted a young list")
	}
}

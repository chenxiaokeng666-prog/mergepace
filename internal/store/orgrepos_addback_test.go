package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// #2074: a removal read before an add-back on another copy and written
// after it leaves no trusted mark, so a redelivery reads the code host
// again; a removal after the add-back window does. An add-back of a
// repository with no row records it too, and holds no place.
func TestOrgReposAddBackRace(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	dropped := func(repo string) bool {
		t.Helper()
		got, err := db.ReposDropped(ctx, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		return got[repo]
	}
	// Copy A drops, copy B adds back, then copy A drops again from a read
	// made before the add-back.
	for _, repo := range []string{"acme/a", "acme/fresh"} {
		if repo == "acme/a" {
			if err := db.DropRepos(ctx, []string{repo}); err != nil {
				t.Fatal(err)
			}
			if !dropped(repo) {
				t.Fatal("a drop isn't trusted")
			}
		}
		if err := db.UndropRepos(ctx, []string{repo}); err != nil {
			t.Fatal(err)
		}
		if dropped(repo) {
			t.Fatalf("%s: added back, still trusted as dropped", repo)
		}
		if held, err := db.CheckRepoAt(ctx, repo, now); err != nil || held {
			t.Fatalf("%s: an add-back holds a place: %v %v", repo, held, err)
		}
		if err := db.DropRepos(ctx, []string{repo}); err != nil {
			t.Fatal(err)
		}
		if dropped(repo) {
			t.Fatalf("%s: a removal written just after an add-back is trusted", repo)
		}
		if held, err := db.CheckRepoAt(ctx, repo, now); err != nil || held {
			t.Fatalf("%s: dropped, but holds a place: %v %v", repo, held, err)
		}
	}
	// Long after the add-back, a removal is trusted again.
	if _, err := db.pool.Exec(ctx, `UPDATE org_repos SET taken = taken - interval '1 hour', dropped = dropped - interval '1 hour' WHERE repo = 'acme/a'`); err != nil {
		t.Fatal(err)
	}
	if err := db.DropRepos(ctx, []string{"acme/a"}); err != nil {
		t.Fatal(err)
	}
	if !dropped("acme/a") {
		t.Fatal("a removal long after the add-back isn't trusted")
	}
	// Taken on again: a place, no mark.
	if taken, err := db.TakeOnRepo(ctx, "acme/fresh", now, true); err != nil || !taken {
		t.Fatalf("an added-back repository taken on: %v %v", taken, err)
	}
	if err := db.UndropRepos(ctx, []string{"acme/fresh"}); err != nil {
		t.Fatal(err)
	}
	if held, err := db.CheckRepoAt(ctx, "acme/fresh", now); err != nil || !held {
		t.Fatalf("an add-back took a held row's place: %v %v", held, err)
	}
}

// #2074: a removal read before an add-back (or a take-on, or "Stop using
// Mergepace") on another copy and written after it leaves no trusted
// mark, for a repository that held a place or was freed too, not only
// for one already dropped. Long after, a removal is trusted again.
func TestOrgReposAddBackRaceHeld(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx, now := context.Background(), time.Now().UTC()
	hourAgo := now.Add(-time.Hour)
	dropped := func(repo string) bool {
		t.Helper()
		got, err := db.ReposDropped(ctx, []string{repo})
		if err != nil {
			t.Fatal(err)
		}
		return got[repo]
	}
	drop := func(repo string) {
		t.Helper()
		if err := db.DropRepos(ctx, []string{repo}); err != nil {
			t.Fatal(err)
		}
	}
	undrop := func(repo string) {
		t.Helper()
		if err := db.UndropRepos(ctx, []string{repo}); err != nil {
			t.Fatal(err)
		}
	}
	takeOn := func(repo string, at time.Time) {
		t.Helper()
		if _, err := db.TakeOnRepo(ctx, repo, at, false); err != nil {
			t.Fatal(err)
		}
	}
	held := func(repo string) bool {
		t.Helper()
		h, err := db.CheckRepoAt(ctx, repo, now)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	// Held an hour: a removal is trusted.
	takeOn("acme/control", hourAgo)
	drop("acme/control")
	if !dropped("acme/control") {
		t.Fatal("a removal of a repository held an hour isn't trusted")
	}

	// Held → added back (keeps its place) → removal: not trusted.
	takeOn("acme/held", hourAgo)
	undrop("acme/held")
	if !held("acme/held") {
		t.Fatal("an add-back took a held row's place")
	}
	drop("acme/held")
	if dropped("acme/held") {
		t.Fatal("held, added back, then a removal: trusted")
	}
	if held("acme/held") {
		t.Fatal("dropped, but holds a place")
	}

	// Dropped → added back → taken on → removal: not trusted.
	drop("acme/taken")
	undrop("acme/taken")
	takeOn("acme/taken", now)
	drop("acme/taken")
	if dropped("acme/taken") {
		t.Fatal("added back, taken on, then a removal: trusted")
	}

	// Freed → added back (stays freed) → taken on → removal: not trusted.
	takeOn("acme/freed", hourAgo)
	if err := db.FreeRepo(ctx, "acme/freed", hourAgo); err != nil {
		t.Fatal(err)
	}
	undrop("acme/freed")
	if taken, err := db.TakeOnRepo(ctx, "acme/freed", now, true); err != nil || taken {
		t.Fatalf("added back, a delivery took the freed row back: %v %v", taken, err)
	}
	drop("acme/freed")
	if dropped("acme/freed") {
		t.Fatal("freed, added back, then a removal: trusted")
	}

	// Long after: trusted again.
	if _, err := db.pool.Exec(ctx, `UPDATE org_repos SET taken = taken - interval '1 hour', dropped = dropped - interval '1 hour' WHERE repo IN ('acme/held', 'acme/taken', 'acme/freed')`); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"acme/held", "acme/taken", "acme/freed"} {
		drop(r)
		if !dropped(r) {
			t.Fatalf("%s: a removal long after the add-back isn't trusted", r)
		}
	}
}

// #2074: two dropped rows meeting in a rename are trusted only if both
// were and neither row's taken is newer than either removal.
func TestOrgReposMoveAddBack(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	// Each pair: the row moved, the row it lands on. Marks are set by
	// hand: removal (dropped >= taken) or add-back (taken > dropped).
	type mark struct{ taken, dropped string }
	removal := func(ago int) mark { return mark{fmt.Sprintf("%d minutes", ago+1), fmt.Sprintf("%d minutes", ago)} }
	addBack := func(ago int) mark { return mark{fmt.Sprintf("%d minutes", ago), fmt.Sprintf("%d minutes", ago+1)} }
	for i, c := range []struct {
		from, to mark
		want     bool
	}{
		{addBack(30), addBack(60), false},
		{removal(30), addBack(60), false},
		{addBack(30), removal(60), false},
		{addBack(60), removal(30), false},
		// Two removals: trusted when both came after both rows were taken;
		// else not (strict: GitHub is read again).
		{mark{"120 minutes", "30 minutes"}, mark{"90 minutes", "60 minutes"}, true},
		{removal(30), removal(60), false},
	} {
		from, to := fmt.Sprintf("acme/from%d", i), fmt.Sprintf("acme/to%d", i)
		for r, m := range map[string]mark{from: c.from, to: c.to} {
			if _, err := db.pool.Exec(ctx, `INSERT INTO org_repos (repo, org, taken, freed, dropped)
				VALUES ($1, 'acme', now() - $2::interval, now(), now() - $3::interval)`, r, m.taken, m.dropped); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.MoveRepo(ctx, from, to); err != nil {
			t.Fatal(err)
		}
		got, err := db.ReposDropped(ctx, []string{to})
		if err != nil || got[to] != c.want {
			t.Fatalf("%d: moved %v onto %v: trusted %v %v, want %v", i, c.from, c.to, got[to], err, c.want)
		}
	}
}

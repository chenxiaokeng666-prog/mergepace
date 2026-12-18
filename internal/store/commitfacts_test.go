package store

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

// #3509: a saved answer is read back by API address, repository (any
// case), kind and key only; an older answer never replaces a newer one; a
// read notes its use; rows unused for a while go; the table stays within
// its bounds, least recently used dropped first.
func TestCommitFactsSaveAndRead(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 23, 10, 0, 0, 0, time.UTC)
	const api = "https://api.github.com"
	save := func(f CommitFact, at time.Time) {
		t.Helper()
		if err := db.SaveCommitFact(ctx, f, at); err != nil {
			t.Fatal(err)
		}
	}
	get := func(api, repo, kind, key string, at time.Time) (string, time.Time, bool) {
		t.Helper()
		f, ok, err := db.CommitFact(ctx, api, repo, kind, key, at)
		if err != nil {
			t.Fatal(err)
		}
		return string(f.Body), f.Saved, ok
	}
	prune := func(at time.Time, b CommitFactBounds) {
		t.Helper()
		if err := db.PruneCommitFacts(ctx, at, b); err != nil {
			t.Fatal(err)
		}
	}

	a := CommitFact{API: api, Repo: "Acme/App", Kind: "accounts", Key: "abc", Body: []byte(`{"v":2}`), Saved: now}
	save(a, now)
	if body, saved, ok := get(api, "acme/app", "accounts", "abc", now); !ok || body != `{"v":2}` || !saved.Equal(now) {
		t.Fatalf("read back %q %v %v", body, saved, ok)
	}
	// Another API address, repository, kind or key: nothing.
	for _, k := range [][4]string{{"https://ghe.example/api/v3", "acme/app", "accounts", "abc"}, {api, "acme/web", "accounts", "abc"}, {api, "acme/app", "modules", "abc"}, {api, "acme/app", "accounts", "abd"}} {
		if _, _, ok := get(k[0], k[1], k[2], k[3], now); ok {
			t.Fatalf("%v answered with acme/app's row", k)
		}
	}
	// An older answer (another copy's, written late) doesn't replace it; a
	// newer one does.
	old := a
	old.Body, old.Saved = []byte(`{"v":1}`), now.Add(-time.Minute)
	save(old, now)
	if body, _, _ := get(api, a.Repo, a.Kind, a.Key, now); body != `{"v":2}` {
		t.Fatalf("an older answer replaced a newer one: %q", body)
	}
	newer := a
	newer.Body, newer.Saved = []byte(`{"v":3}`), now.Add(time.Minute)
	save(newer, now.Add(time.Minute))
	if body, saved, _ := get(api, a.Repo, a.Kind, a.Key, now.Add(time.Minute)); body != `{"v":3}` || !saved.Equal(newer.Saved) {
		t.Fatalf("a newer answer wasn't saved: %q %v", body, saved)
	}

	// A read keeps a row past the unused time; the other goes.
	b := CommitFact{API: api, Repo: "acme/app", Kind: "modules", Key: "def", Body: []byte(`{}`), Saved: now}
	save(b, now)
	get(api, a.Repo, a.Kind, a.Key, now.Add(20*time.Hour))
	prune(now.Add(25*time.Hour), CommitFactBounds{Unused: 24 * time.Hour})
	if _, _, ok := get(api, a.Repo, a.Kind, a.Key, now.Add(25*time.Hour)); !ok {
		t.Fatal("a row read 5 hours ago was deleted")
	}
	if _, _, ok := get(api, b.Repo, b.Kind, b.Key, now.Add(25*time.Hour)); ok {
		t.Fatal("a row unused for 25 hours was kept")
	}

	// Bounds: rows, then bytes, the least recently used dropped first.
	at := now.Add(30 * time.Hour)
	for i := range 20 {
		save(CommitFact{API: api, Repo: "acme/app", Kind: "entries", Key: strconv.Itoa(i), Body: []byte(strings.Repeat("x", 100)), Saved: at}, at.Add(time.Duration(i)*time.Second))
	}
	count := func() int {
		t.Helper()
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM commit_facts`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	prune(at.Add(time.Minute), CommitFactBounds{Rows: 10})
	if n := count(); n != 10 {
		t.Fatalf("rows kept = %d, want 10", n)
	}
	if _, _, ok := get(api, "acme/app", "entries", "19", at.Add(time.Minute)); !ok {
		t.Fatal("the most recently used row was dropped")
	}
	if _, _, ok := get(api, "acme/app", "entries", "0", at.Add(time.Minute)); ok {
		t.Fatal("the least recently used row was kept past the row bound")
	}
	prune(at.Add(2*time.Minute), CommitFactBounds{Bytes: 350})
	if n := count(); n != 3 {
		t.Fatalf("rows kept within 350 bytes = %d, want 3", n)
	}
}

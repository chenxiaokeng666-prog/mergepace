package store

import (
	"context"
	"io/fs"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// The migration on a table with keys in it: existing rows get the default
// name, no short ID and no last-used time, and still load (#274).
func TestTokenNamesMigration(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	db := emptyDB(t)
	before := fstest.MapFS{}
	names, _ := fs.Glob(migrations, "migrations/*.sql")
	found := false
	for _, n := range names {
		if strings.HasSuffix(n, "_token_names.sql") {
			found = true
			continue
		}
		b, _ := fs.ReadFile(migrations, n)
		before[n] = &fstest.MapFile{Data: b}
	}
	if !found {
		t.Fatal("no *_token_names.sql migration")
	}
	if err := db.migrateFrom(ctx, before); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	if _, err := db.pool.Exec(ctx, `INSERT INTO agent_tokens (nonce, repo, made_by, issued, expires) VALUES ('old', 'acme/app', 'octo', $1, $2)`,
		now, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := db.migrateFrom(ctx, migrations); err != nil {
		t.Fatal(err)
	}
	list, err := db.LoadTokens(ctx, now)
	if err != nil || len(list) != 1 {
		t.Fatalf("load: %+v, %v", list, err)
	}
	if got := list[0]; got.Name != agenttoken.DefaultName || got.Shown != "" || !got.LastUsed.IsZero() || got.By != "octo" {
		t.Fatalf("old row: name %q shown %q last used %v by %q", got.Name, got.Shown, got.LastUsed, got.By)
	}
	if err := db.migrateFrom(ctx, migrations); err != nil {
		t.Fatalf("again: %v", err)
	}
}

// Name, short ID and last-used time are saved and read back, through both
// the saving list and the shared keys; a save never moves last used back.
func TestTokenNamesSaved(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	used := now.Add(-time.Hour)
	a := agenttoken.Issued{Nonce: "nonceA1", Repo: "acme/app", By: "octo", Issued: now.Add(-2 * time.Hour), Expires: now.Add(time.Hour),
		Name: "laptop-1", Shown: "nonceA", LastUsed: used}
	if err := db.SaveTokens(ctx, []agenttoken.Issued{a}, now); err != nil {
		t.Fatal(err)
	}
	older := a
	older.LastUsed, older.Name = used.Add(-time.Hour), "renamed"
	if err := db.SaveTokens(ctx, []agenttoken.Issued{older}, now); err != nil {
		t.Fatal(err)
	}
	b := agenttoken.Issued{Nonce: "nonceB1", Repo: "acme/app", By: "octo", Issued: now, Expires: now.Add(time.Hour), Shown: "nonceB"}
	if err := db.Keys().Insert(ctx, b, now); err != nil {
		t.Fatal(err)
	}
	got, err := db.Keys().Keys(ctx, []string{"nonceA1", "nonceB1"})
	if err != nil || len(got) != 2 {
		t.Fatalf("%+v, %v", got, err)
	}
	by := map[string]agenttoken.Issued{}
	for _, x := range got {
		by[x.Nonce] = x
	}
	if x := by["nonceA1"]; x.Name != "laptop-1" || x.Shown != "nonceA" || !x.LastUsed.Equal(used) {
		t.Fatalf("A: %q %q %v", x.Name, x.Shown, x.LastUsed)
	}
	if x := by["nonceB1"]; x.Name != agenttoken.DefaultName || x.Shown != "nonceB" || !x.LastUsed.IsZero() {
		t.Fatalf("B: %q %q %v", x.Name, x.Shown, x.LastUsed)
	}
}

// Keys.Used writes at most once per agenttoken.UsedEvery per key.
func TestKeysUsed(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	k := db.Keys()
	now := time.Now().UTC().Truncate(time.Second)
	if err := k.Insert(ctx, agenttoken.Issued{Nonce: "n1", Repo: "acme/app", Issued: now, Expires: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	read := func() time.Time {
		t.Helper()
		got, err := k.Keys(ctx, []string{"n1"})
		if err != nil || len(got) != 1 {
			t.Fatalf("%+v, %v", got, err)
		}
		return got[0].LastUsed
	}
	for i, at := range []time.Time{now, now.Add(30 * time.Second)} {
		if err := k.Used(ctx, "n1", at); err != nil {
			t.Fatal(err)
		}
		if got := read(); !got.Equal(now) {
			t.Fatalf("use %d: last used %v, want %v", i, got, now)
		}
	}
	if err := k.Used(ctx, "n1", now.Add(agenttoken.UsedEvery)); err != nil {
		t.Fatal(err)
	}
	if got := read(); !got.Equal(now.Add(agenttoken.UsedEvery)) {
		t.Fatalf("a minute later: %v", got)
	}
	if err := k.Used(ctx, "missing", now); err != nil {
		t.Fatal(err)
	}
}

// Keys.CancelRepo cancels only that repository's working access keys, in
// any case, and keeps an earlier cancel as it was.
func TestKeysCancelRepo(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	k := db.Keys()
	now := time.Now().UTC().Truncate(time.Second)
	rows := []agenttoken.Issued{
		{Nonce: "a1", Repo: "acme/app"},
		{Nonce: "a2", Repo: "Acme/App"},
		{Nonce: "a3", Repo: "acme/app", Cancelled: now.Add(-time.Minute), CancelledBy: "octo"},
		{Nonce: "o1", Repo: "acme/other"},
		{Nonce: "w1", Kind: agenttoken.KindWorker, Role: agenttoken.RoleBuilder, Repos: []string{"acme/app"}},
		{Nonce: "s1", Repo: "acme/app", Kind: agenttoken.KindStart, Parent: "w1"},
	}
	for _, r := range rows {
		r.Issued, r.Expires = now.Add(-time.Hour), now.Add(time.Hour)
		if err := k.Insert(ctx, r, now); err != nil {
			t.Fatal(err)
		}
	}
	got, err := k.CancelRepo(ctx, "ACME/app", "admin", 7, now)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	if strings.Join(got, ",") != "a1,a2" {
		t.Fatalf("cancelled %v, want a1,a2", got)
	}
	list, _ := k.Keys(ctx, []string{"a1", "a3", "o1", "w1", "s1"})
	for _, x := range list {
		want := x.Nonce == "a1" || x.Nonce == "a3"
		if !x.Cancelled.IsZero() != want {
			t.Errorf("%s cancelled = %v, want %v", x.Nonce, !x.Cancelled.IsZero(), want)
		}
		switch x.Nonce {
		case "a1":
			if x.CancelledBy != "admin" || x.CancelledByID != 7 {
				t.Errorf("a1 cancelled by %q (%d)", x.CancelledBy, x.CancelledByID)
			}
		case "a3":
			if x.CancelledBy != "octo" {
				t.Errorf("a3's first cancel changed: %q", x.CancelledBy)
			}
		}
	}
	if again, err := k.CancelRepo(ctx, "acme/app", "admin", 7, now); err != nil || len(again) != 0 {
		t.Fatalf("again: %v, %v", again, err)
	}
}

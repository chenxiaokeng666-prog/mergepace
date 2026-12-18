package store

import (
	"context"
	"testing"
	"time"
)

// Saved access answers are read back by repository (any case) and key; a
// newer one is never replaced by an older one; a drop deletes them, for one
// repository or every repository of an owner, and an answer read before
// the drop isn't saved after it (#4009).
func TestAccessFacts(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 24, 9, 0, 0, 0, time.UTC)
	read := func(kind, repo, key string) (AccessFact, bool) {
		t.Helper()
		f, ok, err := db.AccessFact(ctx, kind, repo, key)
		if err != nil {
			t.Fatal(err)
		}
		return f, ok
	}
	save := func(kind, repo, key, value string, at time.Time) {
		t.Helper()
		if err := db.SaveAccessFact(ctx, kind, repo, key, value, at); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := read("require", "acme/app", ""); ok {
		t.Fatal("an answer is read before any was saved")
	}
	if err := db.SaveAccessFact(ctx, "require", "acme", "", "yes", t0); err == nil {
		t.Fatal("an answer naming no repository was saved")
	}
	save("require", "Acme/App", "", "yes", t0)
	if f, ok := read("require", "acme/APP", ""); !ok || f.Value != "yes" || !f.At.Equal(t0) {
		t.Fatalf("read %+v %v, want yes at %v", f, ok, t0)
	}
	if _, ok := read("perm", "acme/app", ""); ok {
		t.Fatal("another kind's answer is read")
	}
	// An older answer saved later (a slower read) keeps the newer one.
	save("require", "acme/app", "", "no", t0.Add(-time.Minute))
	if f, _ := read("require", "acme/app", ""); f.Value != "yes" {
		t.Fatalf("an older answer replaced the newer: %+v", f)
	}
	save("require", "acme/app", "", "no", t0.Add(time.Minute))
	if f, _ := read("require", "acme/app", ""); f.Value != "no" {
		t.Fatalf("a newer answer wasn't saved: %+v", f)
	}

	// One repository's drop leaves the others, and the other kinds.
	save("perm", "acme/app", "1|octo", "write", t0)
	save("perm", "acme/other", "1|octo", "write", t0)
	save("approvers", "acme/app", "", "[]", t0)
	if err := db.DropAccessFacts(ctx, []string{"perm"}, "ACME/app", t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, ok := read("perm", "acme/app", "1|octo"); ok {
		t.Fatal("a dropped answer is still read")
	}
	if _, ok := read("perm", "acme/other", "1|octo"); !ok {
		t.Fatal("another repository's answer was dropped")
	}
	if _, ok := read("approvers", "acme/app", ""); !ok {
		t.Fatal("another kind's answer was dropped")
	}
	// A read that began before the drop isn't saved after it; one after is.
	save("perm", "acme/app", "1|octo", "write", t0.Add(time.Minute))
	if _, ok := read("perm", "acme/app", "1|octo"); ok {
		t.Fatal("an answer read before the drop came back")
	}
	save("perm", "acme/app", "1|octo", "read", t0.Add(3*time.Minute))
	if f, ok := read("perm", "acme/app", "1|octo"); !ok || f.Value != "read" {
		t.Fatalf("an answer read after the drop wasn't saved: %+v %v", f, ok)
	}

	// An owner's drop reaches each of its repositories, not another owner's.
	save("approvers", "acme2/app", "", "[]", t0)
	if err := db.DropAccessFacts(ctx, []string{"perm", "approvers"}, "acme/", t0.Add(4*time.Minute)); err != nil {
		t.Fatal(err)
	}
	for _, r := range []string{"acme/app", "acme/other"} {
		if _, ok := read("perm", r, "1|octo"); ok {
			t.Fatalf("%s's answer outlived its owner's drop", r)
		}
	}
	if _, ok := read("approvers", "acme2/app", ""); !ok {
		t.Fatal("another owner's answer was dropped")
	}
	save("perm", "acme/new", "1|octo", "write", t0.Add(3*time.Minute))
	if _, ok := read("perm", "acme/new", "1|octo"); ok {
		t.Fatal("an answer read before its owner's drop came back")
	}
	if err := db.DropAccessFacts(ctx, []string{"perm"}, "acme", t0); err == nil {
		t.Fatal("a drop naming neither a repository nor an owner was taken")
	}

	// Pruning deletes only the kinds named, read before the time given.
	save("seen", "acme3/", "access", "", t0)
	if err := db.PruneAccessFacts(ctx, []string{"approvers", "require"}, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, ok := read("approvers", "acme2/app", ""); ok {
		t.Fatal("an old answer wasn't pruned")
	}
	if _, ok := read("seen", "acme3/", "access"); !ok {
		t.Fatal("a kind not named was pruned")
	}
	var drops int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM access_fact_drops WHERE kind = 'perm'`).Scan(&drops); err != nil || drops == 0 {
		t.Fatalf("a kind not named lost its drops: %d %v", drops, err)
	}
}

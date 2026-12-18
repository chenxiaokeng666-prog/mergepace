package store

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"
)

// Results are kept per repository (any case), pull request and head with
// the principles' version, read by any copy, replaced on the same head,
// and dropped for the pull request's older heads (#3491).
func TestPrincipleResults(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	read := func(repo string, pr int, head string) (string, []PrincipleResult, bool) {
		t.Helper()
		v, rs, ok, err := db.PrincipleResults(ctx, repo, pr, head)
		if err != nil {
			t.Fatal(err)
		}
		return v, rs, ok
	}
	if _, _, ok := read("acme/app", 1, "aaa"); ok {
		t.Fatal("results before any save")
	}
	if err := db.SavePrincipleResults(ctx, "", 1, "aaa", "v1", nil, t0); err == nil {
		t.Fatal("saved results naming no repository")
	}
	if err := db.SavePrincipleResults(ctx, "acme/app", 1, "aaa", "", nil, t0); err == nil {
		t.Fatal("saved results without the principles' version")
	}
	want := []PrincipleResult{
		{ID: "repo:p1", Result: "pass", Reason: "Tests changed too: a_test.go"},
		{ID: "repo:p2", Result: "fail", Reason: "Added in a.go:12", File: "a.go", Line: 12},
	}
	if err := db.SavePrincipleResults(ctx, "Acme/App", 1, "AAA", "v1", want, t0); err != nil {
		t.Fatal(err)
	}
	v, got, ok := read("acme/APP", 1, "aaa")
	if !ok || v != "v1" || !reflect.DeepEqual(got, want) {
		t.Fatalf("read %q %+v %v, want v1 %+v", v, got, ok, want)
	}
	if _, _, ok := read("acme/app", 2, "aaa"); ok {
		t.Fatal("another pull request's results were read")
	}
	// The same head saved again under new principles replaces them.
	if err := db.SavePrincipleResults(ctx, "acme/app", 1, "aaa", "v2", want[:1], t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if v, got, _ := read("acme/app", 1, "aaa"); v != "v2" || len(got) != 1 {
		t.Fatalf("not replaced: %q %+v", v, got)
	}
	// A newer head drops the older one.
	if err := db.SavePrincipleResults(ctx, "acme/app", 1, "bbb", "v2", want, t0.Add(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := read("acme/app", 1, "aaa"); ok {
		t.Fatal("the older head's results were kept")
	}
	// Too many results are refused; a long reason is cut.
	if err := db.SavePrincipleResults(ctx, "acme/app", 3, "ccc", "v1", make([]PrincipleResult, MaxPrincipleResults+1), t0); err == nil {
		t.Fatal("saved more results than a head keeps")
	}
	long := strings.Repeat("é", maxPrincipleText)
	if err := db.SavePrincipleResults(ctx, "acme/app", 3, "ccc", "v1", []PrincipleResult{{ID: "repo:p1", Result: "fail", Reason: long}}, t0); err != nil {
		t.Fatal(err)
	}
	if _, got, _ := read("acme/app", 3, "ccc"); len(got) != 1 || len(got[0].Reason) > maxPrincipleText || !strings.HasPrefix(long, got[0].Reason) {
		t.Fatalf("reason not cut on a character: %d bytes", len(got[0].Reason))
	}
}

// Past the per-repository cap the oldest heads go; other repositories keep
// theirs.
func TestPrincipleResultsCap(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	if err := db.SavePrincipleResults(ctx, "acme/other", 1, "x", "v", nil, t0); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO principle_results (repo, pr, head, principles, saved_at)
		SELECT 'acme/app', g, 'h', 'v', $1::timestamptz + g * interval '1 second' FROM generate_series(1, $2) g`, t0, maxPrincipleResultRows); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePrincipleResults(ctx, "acme/app", maxPrincipleResultRows+1, "h", "v", nil, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM principle_results WHERE repo = 'acme/app'`).Scan(&n); err != nil || n != maxPrincipleResultRows {
		t.Fatalf("rows %d %v, want %d", n, err, maxPrincipleResultRows)
	}
	if _, _, ok, _ := db.PrincipleResults(ctx, "acme/app", 1, "h"); ok {
		t.Fatal("the oldest head was kept past the cap")
	}
	if _, _, ok, _ := db.PrincipleResults(ctx, "acme/other", 1, "x"); !ok {
		t.Fatal("another repository's results went")
	}
}

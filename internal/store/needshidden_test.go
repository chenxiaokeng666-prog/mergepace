package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/testdb"
)

// #5656: hidden Needs you items are kept per repository (any case) and
// kind, read back by another copy of the store; hiding a key again keeps
// the first who and when; refused input keeps nothing; past the cap for a
// repository and kind the oldest go, and another repository's or kind's
// stay.
func TestNeedsYouHidden(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	other := openTest(t, url) // a second server copy on the same database
	ctx := context.Background()
	t0 := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)

	for name, call := range map[string]func() error{
		"no repository": func() error { return db.HideNeedsYou(ctx, "", "risky_new", []string{"a"}, "octo", t0) },
		"no kind":       func() error { return db.HideNeedsYou(ctx, "acme/app", "", []string{"a"}, "octo", t0) },
		"no keys":       func() error { return db.HideNeedsYou(ctx, "acme/app", "risky_new", nil, "octo", t0) },
		"an empty key":  func() error { return db.HideNeedsYou(ctx, "acme/app", "risky_new", []string{"a", ""}, "octo", t0) },
		"a key too long": func() error {
			return db.HideNeedsYou(ctx, "acme/app", "risky_new", []string{"a", strings.Repeat("k", NeedsYouHiddenKeyMax+1)}, "octo", t0)
		},
		"no time": func() error { return db.HideNeedsYou(ctx, "acme/app", "risky_new", []string{"a"}, "octo", time.Time{}) },
	} {
		if err := call(); err == nil {
			t.Errorf("%s: kept", name)
		}
	}
	if got, err := db.NeedsYouHidden(ctx, "acme/app", "risky_new"); err != nil || len(got) != 0 {
		t.Fatalf("refused items kept: %v %v", got, err)
	}

	if err := db.HideNeedsYou(ctx, "Acme/App", "risky_new", []string{"**/*.pem", ".env*"}, "octo", t0); err != nil {
		t.Fatal(err)
	}
	if err := other.HideNeedsYou(ctx, "acme/app", "risky_new", []string{".env*"}, "hubot", t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := other.NeedsYouHidden(ctx, "ACME/app", "risky_new")
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []string{"**/*.pem", ".env*"}) {
		t.Fatalf("read by another copy: %v %v", got, err)
	}
	var by string
	var at time.Time
	if err := db.pool.QueryRow(ctx, `SELECT by_login, at FROM needs_you_hidden WHERE repo = 'acme/app' AND key = '.env*'`).Scan(&by, &at); err != nil {
		t.Fatal(err)
	}
	if by != "octo" || !at.Equal(t0) {
		t.Errorf("hidden again: by %q at %v, want the first (octo at %v)", by, at, t0)
	}
	if got, _ := db.NeedsYouHidden(ctx, "acme/app", "other_kind"); len(got) != 0 {
		t.Errorf("another kind reads %v", got)
	}

	// The cap: past 1,000 for a repository and kind the oldest go; another
	// repository's stay.
	if err := db.HideNeedsYou(ctx, "acme/other", "risky_new", []string{"x"}, "octo", t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	bulk := make([]string, NeedsYouHiddenMax-1)
	for i := range bulk {
		bulk[i] = fmt.Sprintf("bulk/%04d", i)
	}
	if err := db.HideNeedsYou(ctx, "acme/app", "risky_new", bulk, "octo", t0.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	got, err = db.NeedsYouHidden(ctx, "acme/app", "risky_new")
	if err != nil || len(got) != NeedsYouHiddenMax {
		t.Fatalf("after %d keys: %d kept, %v; want %d", NeedsYouHiddenMax+1, len(got), err, NeedsYouHiddenMax)
	}
	if !slices.Contains(got, "**/*.pem") || !slices.Contains(got, ".env*") {
		t.Errorf("the newest went: %v", got[:2])
	}
	if got, err := db.NeedsYouHidden(ctx, "acme/other", "risky_new"); err != nil || len(got) != 1 {
		t.Errorf("another repository's: %v, %v", got, err)
	}
}

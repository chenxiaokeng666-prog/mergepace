package store

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/principles"
	"github.com/mergepace/mergepace/internal/testdb"
)

// The patterns in force are kept per repository (any case), read by any
// copy (a restart included), written only when they change, and two
// updates at once go one after the other (#3677).
func TestPrinciplePatterns(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	ctx := context.Background()
	if _, ok, err := db.PrinciplePatterns(ctx, "acme/app"); err != nil || ok {
		t.Fatalf("patterns before any save: ok %v, err %v", ok, err)
	}
	if _, err := db.UpdatePrinciplePatterns(ctx, "", func(p principles.Patterns, ok bool) (principles.Patterns, bool) { return p, true }); err == nil {
		t.Fatal("saved patterns naming no repository")
	}
	found := []principles.Pair{{Code: "**/*.go", Test: "**/*_test.go"}}
	merge := func(found []principles.Pair) func(principles.Patterns, bool) (principles.Patterns, bool) {
		return func(p principles.Patterns, ok bool) (principles.Patterns, bool) { return p.Merge(found, ok) }
	}
	first, err := db.UpdatePrinciplePatterns(ctx, "Acme/App", merge(found))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(first.Tests, []string{"**/*_test.go"}) {
		t.Fatalf("first find = %+v", first)
	}
	// Another copy (or the same after a restart) reads them, and a new
	// test pattern found there waits rather than counting.
	other := openTest(t, url)
	next, err := other.UpdatePrinciplePatterns(ctx, "acme/APP", merge(append(found, principles.Pair{Code: "**/*.go", Test: "**/testdata/**"})))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(next.Waiting, []string{"**/testdata/**"}) || !reflect.DeepEqual(next.Tests, first.Tests) {
		t.Fatalf("after a new test pattern = %+v", next)
	}
	got, ok, err := db.PrinciplePatterns(ctx, "acme/app")
	if err != nil || !ok || !reflect.DeepEqual(got, next) {
		t.Fatalf("read back %+v %v %v, want %+v", got, ok, err, next)
	}
	// Accepting is saved with who and when.
	at := time.Date(2026, 11, 22, 9, 0, 0, 0, time.UTC)
	acc, err := db.UpdatePrinciplePatterns(ctx, "acme/app", func(p principles.Patterns, ok bool) (principles.Patterns, bool) {
		return p.Accept("**/testdata/**", "octo", at)
	})
	if err != nil {
		t.Fatal(err)
	}
	got, _, _ = other.PrinciplePatterns(ctx, "acme/app")
	if !reflect.DeepEqual(got.Tests, acc.Tests) || len(got.Waiting) != 0 || len(got.Decided) != 1 || got.Decided[0].By != "octo" || !got.Decided[0].At.Equal(at) {
		t.Fatalf("accepted = %+v", got)
	}
	// Another repository's are its own.
	if _, ok, _ := db.PrinciplePatterns(ctx, "acme/web"); ok {
		t.Fatal("another repository's patterns were read")
	}
	// Two updates at once both land.
	var wg sync.WaitGroup
	for _, test := range []string{"**/a/**", "**/b/**"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := db.UpdatePrinciplePatterns(ctx, "acme/app", merge([]principles.Pair{{Code: "**/*.go", Test: test}})); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, _, _ = db.PrinciplePatterns(ctx, "acme/app")
	if len(got.Waiting) != 2 {
		t.Errorf("waiting after two updates at once = %v, want both", got.Waiting)
	}
}

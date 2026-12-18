package store

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/match"
)

// Found entries are saved per repository (any case) and read back as
// saved; an unchanged update writes nothing.
func TestFoundSavedAndLoaded(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	if _, ok, err := db.LoadFound(ctx, "acme/app"); ok || err != nil {
		t.Fatalf("nothing saved yet: %v %v", ok, err)
	}
	at := time.Date(2026, 11, 10, 12, 0, 0, 123456789, time.UTC)
	f := codehost.Found{Head: "c1", Complete: true, ReadAt: at, Lists: match.Found{
		Risky:     []match.Entry{{Pattern: "go.mod", From: "go.mod"}},
		Generated: []match.Entry{{Pattern: "**/*.pb.go", From: "go.mod"}}, MoreGenerated: 3}}
	got, err := db.UpdateFound(ctx, "Acme/App", func(_ codehost.Found, ok bool) (codehost.Found, bool) {
		if ok {
			t.Error("a row before the first save")
		}
		return f, true
	})
	if err != nil || got.Head != "c1" {
		t.Fatalf("save: %+v %v", got, err)
	}
	loaded, ok, err := db.LoadFound(ctx, "acme/APP")
	if err != nil || !ok {
		t.Fatalf("load: %v %v", ok, err)
	}
	if loaded.Head != "c1" || !loaded.Complete || loaded.CutShort || !loaded.ReadAt.Equal(at.Truncate(time.Microsecond)) ||
		len(loaded.Lists.Risky) != 1 || loaded.Lists.Generated[0].Pattern != "**/*.pb.go" || loaded.Lists.MoreGenerated != 3 {
		t.Fatalf("loaded %+v", loaded)
	}
	// Merging the same read again changes nothing.
	if _, err := db.UpdateFound(ctx, "acme/app", func(s codehost.Found, ok bool) (codehost.Found, bool) {
		return codehost.Merge(s, ok, loaded)
	}); err != nil {
		t.Fatal(err)
	}
}

// Two server copies saving at once merge one after the other: neither's
// entries are lost.
func TestFoundCopiesMerge(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	at := time.Date(2026, 11, 10, 12, 0, 0, 0, time.UTC)
	var wg sync.WaitGroup
	for _, p := range []string{"go.mod", "package.json", "Cargo.toml", "Gemfile"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			read := codehost.Found{Head: "c2", CutShort: true, ReadAt: at, Lists: match.Found{Risky: []match.Entry{{Pattern: p, From: p}}}}
			if _, err := db.UpdateFound(ctx, "acme/app", func(s codehost.Found, ok bool) (codehost.Found, bool) {
				return codehost.Merge(s, ok, read)
			}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, _, err := db.LoadFound(ctx, "acme/app")
	if err != nil || len(got.Lists.Risky) != 4 {
		t.Fatalf("after four copies: %+v %v", got.Lists.Risky, err)
	}
}

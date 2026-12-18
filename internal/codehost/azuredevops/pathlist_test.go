package azuredevops

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

func TestChangedPaths(t *testing.T) {
	t.Parallel()
	srv, n := fakeAzureDevOps(t)
	a := newAdapter(t, srv)
	ctx := context.Background()

	before := n.hits.Load()
	got, err := a.ChangedPaths(ctx, repoID, 1)
	if err != nil || !slices.Equal(got, []string{"src/a.go", "src/new.go", "src/old.go"}) {
		t.Errorf("ChangedPaths(1) = %v, %v; want a rename under both names, no folder, no repeat", got, err)
	}
	if reads := n.hits.Load() - before; reads != 2 {
		t.Errorf("ChangedPaths made %d reads; want 2 (the iterations, then the newest one's changes)", reads)
	}

	// 250 files over three pages: only the first page is read.
	before = n.hits.Load()
	got, err = a.ChangedPaths(ctx, repoID, pagedPR)
	if err != nil || len(got) != pageSize {
		t.Errorf("ChangedPaths(%d) = %d paths, %v; want the first page (%d), as it is", pagedPR, len(got), err, pageSize)
	}
	if reads := n.hits.Load() - before; reads != 2 {
		t.Errorf("ChangedPaths of a long list made %d reads; want 2, none for more", reads)
	}

	for _, num := range []int{0, -1, 999} {
		if got, err := a.ChangedPaths(ctx, repoID, num); !errors.Is(err, codehost.ErrNotFound) || got != nil {
			t.Errorf("ChangedPaths(%d) = %v, %v; want ErrNotFound and no list", num, got, err)
		}
	}
	if _, err := a.ChangedPaths(ctx, "nope", 1); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("ChangedPaths in a bad repository = %v; want ErrNotFound", err)
	}
	for _, id := range []string{hiddenID, brokenID} {
		if got, err := a.ChangedPaths(ctx, id, 1); err == nil || got != nil {
			t.Errorf("ChangedPaths in repository %s = %v, %v; want an error, not an empty list", id, got, err)
		}
	}
}

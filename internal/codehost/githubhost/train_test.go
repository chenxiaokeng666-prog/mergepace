package githubhost

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/github"
)

func TestAdapterTrainBranchCalls(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	api := &fakeAPI{full: "acme/app", trees: map[string]string{"a": "t1", "b": "t1", "c": "t2"}}
	h := NewAdapter(api, "gh", "", "")
	if !h.Caps().Has(codehost.CapTrain) {
		t.Fatal("GitHub must say it can build a train's branch")
	}
	if err := h.CreateBranch(ctx, "no-such-id", "mergepace/train/1", "m"); !errors.Is(err, codehost.ErrNotFound) {
		t.Fatalf("an unknown repository = %v, want ErrNotFound", err)
	}
	r, err := h.Repo(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.CreateBranch(ctx, r.ID, "mergepace/train/1", "m"); err != nil {
		t.Fatal(err)
	}
	if sha, err := h.MergeInto(ctx, r.ID, "mergepace/train/1", "h1"); err != nil || sha != "new-h1" {
		t.Fatalf("MergeInto = %q, %v", sha, err)
	}
	if err := h.DeleteBranch(ctx, r.ID, "mergepace/train/1"); err != nil {
		t.Fatal(err)
	}
	want := []string{"create acme/app mergepace/train/1 m", "merge mergepace/train/1 h1", "delete mergepace/train/1"}
	if !slices.Equal(api.calls, want) {
		t.Errorf("calls = %q, want %q", api.calls, want)
	}

	api.mergeErr = github.ErrMergeConflict
	if _, err := h.MergeInto(ctx, r.ID, "mergepace/train/1", "h2"); !errors.Is(err, codehost.ErrConflict) {
		t.Errorf("a conflict = %v, want ErrConflict", err)
	}
	api.mergeErr = notFound()
	if _, err := h.MergeInto(ctx, r.ID, "mergepace/train/1", "h3"); !errors.Is(err, codehost.ErrNotFound) {
		t.Errorf("a missing head = %v, want ErrNotFound", err)
	}

	if same, err := h.SameTree(ctx, r.ID, "a", "b"); err != nil || !same {
		t.Errorf("same trees = %v, %v", same, err)
	}
	if same, err := h.SameTree(ctx, r.ID, "a", "c"); err != nil || same {
		t.Errorf("different trees = %v, %v", same, err)
	}
	if same, err := h.SameTree(ctx, r.ID, "a", "unread"); err == nil || same {
		t.Errorf("an unread tree = %v, %v: want an error, never the same", same, err)
	}
}

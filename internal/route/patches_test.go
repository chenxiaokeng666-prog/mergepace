package route

import (
	"context"
	"errors"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

type fakeGH struct {
	p   github.PullPatches
	err error
}

func (f fakeGH) PullPatches(context.Context, string, string, int) (github.PullPatches, error) {
	return f.p, f.err
}

func TestPatchSourceFrom(t *testing.T) {
	t.Parallel()
	ps := PatchSourceFrom(fakeGH{p: github.PullPatches{Complete: false, Files: []github.FilePatch{
		{Path: "a.go", Previous: "b.go", Additions: 3, Deletions: 1, Cut: true, Added: []github.AddedLine{{Line: 4, Text: "x"}}},
	}}})
	got, err := ps.PullPatches(context.Background(), "o", "r", 1)
	if err != nil || got.Complete || len(got.Files) != 1 || !got.Files[0].Cut || got.Files[0].Added[0] != (AddedLine{4, "x"}) ||
		got.Files[0].Previous != "b.go" || got.Files[0].Additions != 3 || got.Files[0].Deletions != 1 {
		t.Fatalf("got %+v, %v", got, err)
	}
	boom := errors.New("boom")
	if _, err := PatchSourceFrom(fakeGH{err: boom}).PullPatches(context.Background(), "o", "r", 1); !errors.Is(err, boom) {
		t.Fatalf("err %v", err)
	}
}

// A Source without the interface fails closed with a plain error.
func TestReadPatchesNoSource(t *testing.T) {
	t.Parallel()
	if _, err := ReadPatches(context.Background(), nil, "o", "r", 1); !errors.Is(err, ErrNoPatchSource) {
		t.Fatalf("err %v", err)
	}
}

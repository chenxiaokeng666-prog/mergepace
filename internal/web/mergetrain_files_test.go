package web

import (
	"context"
	"errors"
	"slices"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/mergequeue"
)

// filesHost counts ChangeFiles reads; only that method is used.
type filesHost struct {
	codehost.Host
	mu    sync.Mutex
	calls map[int]int
	files map[int]codehost.Files
	err   error
}

func (h *filesHost) ChangeFiles(_ context.Context, _ string, n int) (codehost.Files, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls[n]++
	return h.files[n], h.err
}

func TestTrainFillFilesReadsOncePerHead(t *testing.T) {
	t.Parallel()
	s := &Server{}
	h := &filesHost{calls: map[int]int{}, files: map[int]codehost.Files{
		1: {Paths: []string{"a.go"}},
		2: {Paths: []string{"b.go"}},
		3: {TooMany: true},
	}}
	ready := func(head1 string) []mergequeue.Ready {
		return []mergequeue.Ready{{Number: 1, Head: head1}, {Number: 2, Head: "h2"}, {Number: 3, Head: "h3"}}
	}
	ctx := context.Background()

	r := ready("h1")
	s.trainFillFiles(ctx, h, "acme/app", "id", r)
	if !slices.Equal(r[0].Files, []string{"a.go"}) || r[2].Files != nil {
		t.Fatalf("files = %v, %v: want a.go and none for a cut-short list", r[0].Files, r[2].Files)
	}
	r = ready("h1")
	s.trainFillFiles(ctx, h, "acme/app", "id", r)
	if h.calls[1] != 1 || h.calls[2] != 1 {
		t.Errorf("reads of the same heads = %v, want one each", h.calls)
	}
	if !slices.Equal(r[1].Files, []string{"b.go"}) {
		t.Errorf("kept files = %v, want b.go", r[1].Files)
	}
	if h.calls[3] != 2 {
		t.Errorf("a cut-short list was read %d times, want 2 (never kept)", h.calls[3])
	}
	r = ready("h1b")
	s.trainFillFiles(ctx, h, "acme/app", "id", r)
	if h.calls[1] != 2 || h.calls[2] != 1 {
		t.Errorf("after a push to #1: reads = %v, want #1 twice and #2 once", h.calls)
	}
}

func TestTrainFillFilesKeepsNothingOnError(t *testing.T) {
	t.Parallel()
	s := &Server{}
	h := &filesHost{calls: map[int]int{}, files: map[int]codehost.Files{1: {Paths: []string{"a.go"}}}, err: errors.New("down")}
	r := []mergequeue.Ready{{Number: 1, Head: "h1"}}
	s.trainFillFiles(context.Background(), h, "acme/app", "id", r)
	h.err = nil
	s.trainFillFiles(context.Background(), h, "acme/app", "id", r)
	if h.calls[1] != 2 || !slices.Equal(r[0].Files, []string{"a.go"}) {
		t.Errorf("reads = %d, files = %v: want a read again after an error", h.calls[1], r[0].Files)
	}
}

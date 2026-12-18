package web

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
)

// countingRepoFiles counts the reads of the repository's settings file.
type countingRepoFiles struct {
	fakeRepoFiles
	reads *atomic.Int32
}

func (c countingRepoFiles) DefaultHead(ctx context.Context, owner, name string) (string, string, error) {
	c.reads.Add(1)
	return c.fakeRepoFiles.DefaultHead(ctx, owner, name)
}

// #4414: with labels off, tasks set aside don't read .mergepace.yml again
// for each one (or each run): at most one read per dispatcher run, and none
// when no task is at the limit.
func TestReviewRoundsReadsLabelSettingOnce(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	book, h := newRoundBook(), &labelHost{}
	for _, task := range []string{"#3", "#4", "#5"} {
		book.set(task, 2)
	}
	app := roundsServer(t, book, h, "")
	reads := &atomic.Int32{}
	app.RepoFiles = countingRepoFiles{fakeRepoFiles{}, reads}
	// Every call to Now is an hour later, so no read is ever served from
	// the cache of an earlier one.
	clock := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	app.Now = func() time.Time { clock = clock.Add(time.Hour); return clock }

	// None at the limit: nothing is read.
	app.reviewRounds(ctx, "acme/app", []dispatch.ChangeRequest{{PR: 10, ReviewID: "r1", ReviewAt: clock, Task: "#9"}}, nil)
	if n := reads.Load(); n != 0 {
		t.Fatalf("no task at the limit: %d reads, want 0", n)
	}
	// Three at the limit: one read.
	list := []dispatch.ChangeRequest{
		{PR: 3, ReviewID: "r3", ReviewAt: clock, Task: "#3"},
		{PR: 4, ReviewID: "r4", ReviewAt: clock, Task: "#4"},
		{PR: 5, ReviewID: "r5", ReviewAt: clock, Task: "#5"},
	}
	app.reviewRounds(ctx, "acme/app", list, nil)
	if n := reads.Load(); n != 1 {
		t.Fatalf("three tasks at the limit: %d reads, want 1", n)
	}
	if got := h.got(); len(got) != 0 {
		t.Fatalf("labels off, but calls %v", got)
	}
}

package web

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/agentrules"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
)

// Send back after a restart or on another server copy (#4120): with nothing
// kept in memory, the dispatcher reads the principle results the merge
// check saved for the head, and keeps what it read.

// countingPrinciples counts reads of a PrincipleResultStore and can fail them.
type countingPrinciples struct {
	PrincipleResultStore
	mu    sync.Mutex
	reads int
	err   error
}

func (c *countingPrinciples) PrincipleResults(ctx context.Context, repo string, pr int, head string) (string, []store.PrincipleResult, bool, error) {
	c.mu.Lock()
	c.reads++
	err := c.err
	c.mu.Unlock()
	if err != nil {
		return "", nil, false, err
	}
	return c.PrincipleResultStore.PrincipleResults(ctx, repo, pr, head)
}

func (c *countingPrinciples) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// restarted checks #42 (saving its results), then forgets what the check
// kept in memory, as a restart or another copy has it.
func restarted(t *testing.T, blocks []agentrules.Block) (*Server, *countingPrinciples) {
	t.Helper()
	app, _, db, _, _ := principleSite(t, blocks)
	run42(t, app)
	if db.saves == 0 {
		t.Fatal("the check saved no results")
	}
	cdb := &countingPrinciples{PrincipleResultStore: db}
	app.KeepPrincipleResults(cdb)
	q := app.queue()
	q.mu.Lock()
	q.sendBack = nil
	q.mu.Unlock()
	return app, cdb
}

func TestSendBackFromSavedResults(t *testing.T) {
	t.Parallel()
	app, db := restarted(t, sendBackBlocks(agentrules.SendBack))
	ctx := context.Background()
	got := app.sendBackOn(ctx, "acme/app", 42, "abc123")
	if len(got) != 1 || got[0].ID != "repo:p3" {
		t.Fatalf("sendBackOn = %+v, want p3 failing", got)
	}
	// Kept: a second run reads nothing more.
	if again := app.sendBackOn(ctx, "acme/app", 42, "abc123"); len(again) != 1 {
		t.Fatalf("second run = %+v", again)
	}
	if n := db.count(); n != 1 {
		t.Fatalf("store reads = %d, want 1", n)
	}
}

func TestSendBackSavedOtherHeadOrNoneSendsNothing(t *testing.T) {
	t.Parallel()
	app, _ := restarted(t, sendBackBlocks(agentrules.SendBack))
	ctx := context.Background()
	if got := app.sendBackOn(ctx, "acme/app", 42, "def456"); len(got) != 0 {
		t.Fatalf("results saved for an older head sent back %+v", got)
	}
	if got := app.sendBackOn(ctx, "acme/app", 43, "abc123"); len(got) != 0 {
		t.Fatalf("no saved results sent back %+v", got)
	}
}

func TestSendBackSavedUnderOtherPrinciplesSendsNothing(t *testing.T) {
	t.Parallel()
	app, _ := restarted(t, sendBackBlocks(agentrules.SendBack))
	// The principles in force changed since the results were saved.
	if _, _, err := app.Settings.Update("acme/app", func(st *settings.Settings) { st.AgentRules = principleBlocks() }); err != nil {
		t.Fatal(err)
	}
	if got := app.sendBackOn(context.Background(), "acme/app", 42, "abc123"); len(got) != 0 {
		t.Fatalf("results under other principles sent back %+v", got)
	}
}

func TestSendBackReadErrorSendsNothingAndKeepsNothing(t *testing.T) {
	t.Parallel()
	app, db := restarted(t, sendBackBlocks(agentrules.SendBack))
	db.mu.Lock()
	db.err = errors.New("database down")
	db.mu.Unlock()
	ctx := context.Background()
	if got := app.sendBackOn(ctx, "acme/app", 42, "abc123"); len(got) != 0 {
		t.Fatalf("a read error sent back %+v", got)
	}
	if n := db.count(); n != 1 {
		t.Fatalf("store reads = %d, want 1 in one run", n)
	}
	// Nothing was kept on the error: the next run reads again and works.
	db.mu.Lock()
	db.err = nil
	db.mu.Unlock()
	if got := app.sendBackOn(ctx, "acme/app", 42, "abc123"); len(got) != 1 {
		t.Fatalf("after the database came back: %+v", got)
	}
}

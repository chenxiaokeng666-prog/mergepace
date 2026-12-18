package main

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/decisions"
	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/store"
)

// #4937: the decisions' daily cleanup is a job on the due-work scheduler
// in requests mode, and deletes through the open database what
// decisions.Keep picks; without a database it does nothing.
func TestDecisionsCleanupJob(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	p, _, app := newPersister(t, freshDB(t))
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return now }

	// No database yet: nothing to do, no failure.
	if err := p.cleanDecisions(ctx); err != nil {
		t.Fatalf("without a database: %v", err)
	}

	due, err := duework.New(dueWorkDB{p.conn.Load}, duework.Options{Holder: "test"})
	if err != nil {
		t.Fatal(err)
	}
	app.Due = due
	p.registerDueJobs()
	if !registered(due, jobDecisionsCleanup) {
		t.Fatalf("%q isn't on the due-work scheduler", jobDecisionsCleanup)
	}

	p.conn.Store(p.db)
	db := launcherDB{p}
	var ids []int64
	for _, text := range []string{"old", "kept"} {
		d, err := db.SaveDecision(ctx, decisions.Decision{Repo: "acme/app", Text: text, Who: "alex", When: now.AddDate(-2, 0, 0)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, d.ID)
	}
	if ok, err := db.StrikeDecision(ctx, "acme/app", ids[0], "octo", now.AddDate(0, 0, -(decisions.StruckKeepDays+1))); err != nil || !ok {
		t.Fatalf("strike: %v, %v", ok, err)
	}
	if err := p.cleanDecisions(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := db.Decisions(ctx, "acme/app", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Text != "kept" {
		t.Errorf("left %+v, want only the standing one", list)
	}
}

// Without a database the launcher store's decisions answer
// web.ErrNoDatabase, which the pages turn into "needs a database".
func TestDecisionsWithoutDatabase(t *testing.T) {
	t.Parallel()
	p := &persister{}
	p.conn.ensure()
	_, err := launcherDB{p}.SaveDecision(context.Background(), decisions.Decision{Repo: "acme/app", Text: "x", Who: "alex"})
	if err == nil {
		t.Fatal("saved without a database")
	}
	if err != store.ErrNotOpen {
		t.Errorf("err = %v, want %v", err, store.ErrNotOpen)
	}
}

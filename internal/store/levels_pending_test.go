package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

// Adds for new repositories at once, with the list nearly full, never leave
// more than MaxLevelPending rows (#4326).
func TestAddLevelPendingCapHoldsForAddsAtOnce(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	const room, adds = 5, 30
	if _, err := db.pool.Exec(ctx, `INSERT INTO level_pending (repo, mode, by_id, by_login, seq)
		SELECT 'many/r' || lpad(i::text, 5, '0'), 'watch', '', 'mergepace', nextval('level_pending_seq') FROM generate_series(1, $1) i`, MaxLevelPending-room); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	refused := 0
	for i := range adds {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, err := db.AddLevelPending(ctx, LevelPending{Repo: fmt.Sprintf("new/r%02d", i), Mode: "watch", By: alice}, nil)
			switch {
			case errors.Is(err, ErrTooManyPending):
				mu.Lock()
				refused++
				mu.Unlock()
			case err != nil:
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM level_pending`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != MaxLevelPending || refused != adds-room {
		t.Fatalf("rows %d (want %d), refused %d (want %d)", n, MaxLevelPending, refused, adds-room)
	}
}

// A new repository's preset waits for its level with its Agent starts a
// day and Reviewers at once, not only agents at the same time (#4553):
// kept, read back, put back by RestoreLevelPending and moved with a
// rename; refused on their own or below 0.
func TestLevelPendingKeepsStartsAndReviewers(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	if _, err := db.pool.Exec(ctx, `INSERT INTO repo_settings (repo, settings, updated_at, host, repo_id) VALUES
		('fabrikam/app', '{"repo":"fabrikam/app","label":"a","min_agents":1,"max_agents":2,"target_merge_hours":1,"claim_minutes":30}', now(), 'github.com', '300')`); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []LevelPending{
		{Repo: "fabrikam/app", Mode: "watch", Starts: 10, By: ServerWho},
		{Repo: "fabrikam/app", Mode: "watch", Reviewers: 1, By: ServerWho},
		{Repo: "fabrikam/app", Agents: true, Fewest: 1, Most: 2, Starts: -1, By: ServerWho},
		{Repo: "fabrikam/app", Agents: true, Fewest: 1, Most: 2, Reviewers: -1, By: ServerWho},
	} {
		if _, _, err := db.AddLevelPending(ctx, bad, nil); err == nil {
			t.Errorf("kept %+v", bad)
		}
	}
	want := LevelPending{Repo: "fabrikam/app", Agents: true, Fewest: 1, Most: 2, Starts: 10, Reviewers: 1, By: ServerWho}
	kept, _, err := db.AddLevelPending(ctx, want, nil)
	if err != nil || kept.Starts != 10 || kept.Reviewers != 1 {
		t.Fatalf("add = %+v, %v", kept, err)
	}
	got, ok, err := db.LevelPendingFor(ctx, "fabrikam/app")
	if err != nil || !ok || got.Starts != 10 || got.Reviewers != 1 {
		t.Fatalf("read = %+v, %v, %v", got, ok, err)
	}
	if list, _, err := db.LevelsPending(ctx); err != nil || len(list) != 1 || list[0].Starts != 10 || list[0].Reviewers != 1 {
		t.Fatalf("list = %+v, %v", list, err)
	}
	// A later add that waits for agents with fewer starts, then fails: the
	// row is put back with what waited before.
	later, _, err := db.AddLevelPending(ctx, LevelPending{Repo: "fabrikam/app", Agents: true, Fewest: 1, Most: 1, Starts: 5, By: ServerWho},
		func(was, add LevelPending) LevelPending { return add })
	if err != nil || later.Starts != 5 || later.Reviewers != 0 {
		t.Fatalf("later add = %+v, %v", later, err)
	}
	back, put, err := db.RestoreLevelPending(ctx, got, later.Seq)
	if err != nil || !put || back.Starts != 10 || back.Reviewers != 1 {
		t.Fatalf("restore = %+v, %v, %v", back, put, err)
	}
	if _, err := db.RenameRepo(ctx, "github.com", "300", "fabrikam/app2"); err != nil {
		t.Fatal(err)
	}
	moved, ok, err := db.LevelPendingFor(ctx, "fabrikam/app2")
	if err != nil || !ok || moved.Starts != 10 || moved.Reviewers != 1 || moved.Most != 2 {
		t.Fatalf("after the rename = %+v, %v, %v", moved, ok, err)
	}
}

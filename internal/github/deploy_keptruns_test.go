package github

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// #3866: when the kept runs are at their cap and show fewer of a commit's
// runs than asked, older ones may have been dropped, so CommitRuns reads
// GitHub (and the answer fills the table); below the cap they answer alone.
func TestCommitRunsAtCapReadsGitHub(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	const sha, other = "abc1234abc1234abc1234abc1234abc1234abc12", "def5678def5678def5678def5678def5678def56"
	run := func(id int64, head string) Run {
		return Run{ID: id, RunAttempt: 1, Name: "ci", Path: ".github/workflows/ci.yml", HeadBranch: "main", HeadSHA: head,
			Event: "push", Status: "completed", Conclusion: "success", CreatedAt: t0, UpdatedAt: t0}
	}
	var calls atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []Run{run(2, sha), run(1, sha)}})
	}))
	defer srv.Close()
	feed := &memFeed{}
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Now: func() time.Time { return t0 }}
	c.KeepRuns(feed)
	ctx := context.Background()
	read := func() {
		t.Helper()
		got, err := c.CommitRuns(ctx, "o", "r", sha, 3)
		if err != nil || len(got) != 2 {
			t.Fatalf("CommitRuns = %+v, %v; want 2 runs", got, err)
		}
	}
	read() // before any fill: GitHub, which fills
	if err := c.NoteRunEvent(ctx, "o", "r", run(2, sha)); err != nil {
		t.Fatal(err)
	}
	read()
	if calls.Load() != 1 {
		t.Fatalf("below the cap: calls = %d, want 1", calls.Load())
	}
	feed.mu.Lock()
	for i := int64(0); i < FeedRunsKept; i++ {
		feed.runs[1000+i] = run(1000+i, other)
	}
	feed.mu.Unlock()
	read()
	if calls.Load() != 2 {
		t.Fatalf("at the cap: calls = %d, want 2", calls.Load())
	}
}

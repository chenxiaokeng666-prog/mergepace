package route

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/listcache"
)

// With the release-notes cache full of one organization's entries, another
// organization's state is kept, so its next check makes no extra read (#3508).
func TestReleaseStateEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	tf := &teamFake{fake: baseFake(), mergedPRs: []github.PullRequest{mergedAt(31, 2*time.Hour)}, notesAt: now.Add(-8 * 24 * time.Hour)}
	r := teamRouter(t, tf, func(cfg *config.Config) { cfg.DocsTasks = "off"; cfg.ReleaseNotes = "weekly" })
	r.release = listcache.NewLRU[string, releaseState](3, 3, repoOwner)
	ctx := context.Background()
	check := func(repo string) {
		r.releaseTask(ctx, tf, repo, r.Config, true, 0, nil, now)
	}
	check("acme/app")
	for _, repo := range []string{"big/one", "big/two", "big/three"} {
		check(repo)
	}
	if r.release.Len() != 3 {
		t.Fatalf("len = %d, want 3", r.release.Len())
	}
	reads := tf.lastReads
	check("acme/app")
	if tf.lastReads != reads {
		t.Fatalf("another organization's state was dropped: %d extra reads", tf.lastReads-reads)
	}
	if _, ok := r.release.Get("big/one"); ok {
		t.Fatal("the busiest organization's oldest state was kept")
	}
}

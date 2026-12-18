package dispatch

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the held reasons full of one organization's repositories, another
// organization's last held reason is still shown, and the full caches give
// up the busiest organization's oldest, never everything (#3508).
func TestHeldReasonsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	r := &Runner{}
	r.lastHeld = listcache.NewLRU[string, map[string]time.Time](3, 3, repoOwner)
	r.lastCodes = listcache.NewLRU[string, map[string]Hold](3, 3, repoOwner)
	r.lastHolds = listcache.NewLRU[string, map[string]bool](3, 3, repoOwner)
	r.lastRun = listcache.NewLRU[string, time.Time](3, 3, repoOwner)
	for _, repo := range []string{"acme/app", "Big/one", "big/two", "big/three"} {
		run := r.heldLog(repo)
		run.addHold(Hold{Why: "held in " + repo, Reason: HeldFixMainStalled, PR: 1})
		run.done(context.Background(), true)
	}
	if got := r.Held("acme/app"); len(got) != 1 {
		t.Fatalf("another organization's held reason was lost: %+v", got)
	}
	if got := r.Held("big/one"); got != nil {
		t.Fatalf("the busiest organization's oldest held reason was kept: %+v", got)
	}
	if got := r.Held("big/three"); len(got) != 1 {
		t.Fatalf("the newest held reason was not kept: %+v", got)
	}
	for name, n := range map[string]int{"lastHeld": r.lastHeld.Len(), "lastCodes": r.lastCodes.Len(),
		"lastHolds": r.lastHolds.Len(), "lastRun": r.lastRun.Len()} {
		if n > 3 {
			t.Errorf("%s holds %d, want at most 3", name, n)
		}
	}
}

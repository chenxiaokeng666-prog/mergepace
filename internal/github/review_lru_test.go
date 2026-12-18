package github

import (
	"fmt"
	"testing"
	"time"
)

// With the kept answers full of one organization's repositories, another
// organization's answer read a moment ago stays: no new read of GitHub.
func TestRequiredAnswersEvictPerOrganization(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	apps := map[string]map[int64]bool{"ci": {1: true}}
	c := &Client{BaseURL: "https://api.example"}
	k := c.kept()
	other := c.BaseURL + "\x00acme/app\x00main"
	k.required.put(other, apps, now)
	k.branches.put(c.BaseURL+"\x00acme/app\x00main", branchAnswer{}, now)
	for i := range requiredCacheMax + 10 {
		key := fmt.Sprintf("%s\x00big/repo%d\x00main", c.BaseURL, i)
		k.required.put(key, apps, now)
		k.branches.put(key, branchAnswer{}, now)
	}
	if n := k.required.lru().Len(); n > requiredCacheMax {
		t.Fatalf("required holds %d answers, want at most %d", n, requiredCacheMax)
	}
	if n := k.branches.lru().Len(); n > requiredCacheMax {
		t.Fatalf("branches holds %d answers, want at most %d", n, requiredCacheMax)
	}
	if _, ok := k.required.get(other, now); !ok {
		t.Error("acme's required answer was dropped when another organization filled the cache")
	}
	if _, ok := k.branches.get(other, now); !ok {
		t.Error("acme's branch answer was dropped when another organization filled the cache")
	}
}

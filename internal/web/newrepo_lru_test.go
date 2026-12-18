package web

import (
	"fmt"
	"testing"
	"time"
)

// Full of one organization's repositories, the caches of #5454 keep
// another organization's entry.
func TestNewRepoCachesEvictPerOrganization(t *testing.T) {
	t.Parallel()

	t.Run("new-repository marks", func(t *testing.T) {
		t.Parallel()
		var n newSeen
		n.first("other/app")
		for i := 0; i < newSeenMax+10; i++ {
			n.first(fmt.Sprintf("acme/r%d", i))
		}
		if n.first("other/app") {
			t.Fatal("another organization's repository was treated as new")
		}
		if n.seen.Len() != newSeenMax {
			t.Fatalf("%d marks kept, want %d", n.seen.Len(), newSeenMax)
		}
	})

	t.Run("CI sign-in counts", func(t *testing.T) {
		t.Parallel()
		var u ciLimit
		now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
		other := "github.com|2|1"
		for range ciLoginsPerHour {
			u.allow(other, now)
		}
		for i := 0; i < ciLoginRepos+10; i++ {
			u.allow(fmt.Sprintf("github.com|1|%d", i), now)
		}
		if u.allow(other, now) {
			t.Fatal("another organization's hourly count was reset")
		}
	})

	t.Run("watchdog marks", func(t *testing.T) {
		t.Parallel()
		var w watchdogState
		w.mu.Lock()
		defer w.mu.Unlock()
		kept := w.watch("other/app")
		kept.asked = true
		for i := 0; i < watchdogRepos+10; i++ {
			w.watch(fmt.Sprintf("acme/r%d", i))
		}
		if !w.watch("other/app").asked {
			t.Fatal("another organization's memory was dropped")
		}
		if w.repos.Len() != watchdogRepos {
			t.Fatalf("%d repositories kept, want %d", w.repos.Len(), watchdogRepos)
		}
	})
}

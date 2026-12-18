package setupcheck

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the unsaved notes full of one organization's, another organization's
// is kept, and it is taken to be saved on the next round (#3508).
func TestUnsavedEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	note := Noted{IssueRefused: IssueIssuesOff, IssueAt: at}
	r := &Runner{}
	r.unsaved = listcache.NewLRU[string, Noted](3, 3, repoOwner)
	r.keepUnsaved("acme/app", note)
	r.keepUnsaved("big/one", note)
	r.keepUnsaved("big/two", note)
	r.keepUnsaved("Big/Three", note)
	if r.unsaved.Len() != 3 {
		t.Fatalf("len = %d, want 3", r.unsaved.Len())
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if got := r.takeUnsavedLocked("acme/app"); got.empty() {
		t.Fatal("another organization's unsaved note was dropped")
	}
	if got := r.takeUnsavedLocked("big/one"); !got.empty() {
		t.Fatal("the busiest organization's oldest note was kept")
	}
	if got := r.takeUnsavedLocked("big/three"); got.empty() {
		t.Fatal("the new note was not kept")
	}
}

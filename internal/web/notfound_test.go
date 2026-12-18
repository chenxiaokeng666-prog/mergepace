package web

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"
)

// An unknown page reads the repository list from the git host once, not
// once for the list and again for the message (#5037).
func TestNotFoundReadsRepositoryListOnce(t *testing.T) {
	t.Parallel()

	srv, app := settingsSite(t)
	var reads atomic.Int32
	app.mu.Lock()
	app.listReposFn = func(context.Context, *http.Request) ([]string, error) {
		reads.Add(1)
		return []string{"acme/app"}, nil
	}
	app.mu.Unlock()
	if code, _ := get(t, http.DefaultClient, srv.URL+"/nothing-here"); code != http.StatusNotFound {
		t.Fatalf("/nothing-here: %d, want 404", code)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("repository list read %d times, want 1", n)
	}
}

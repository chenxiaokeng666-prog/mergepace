package web

import (
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/launcher"
)

// #4916: in requests mode a call-in is in the database when the request
// returns, with no worker running and nothing queued in memory.
func TestCallInSavedInTheRequest(t *testing.T) {
	t.Parallel()
	app, u, db := launcherServer(t)
	app.Background = duework.Requests
	api := strings.TrimSuffix(u, "/launchers")
	now := time.Now()
	db.saved["l-1"] = sealedLauncher(t, app, "l-1", "acme/app")
	db.starts = []launcher.Start{sentStart("acme/app", "s-aaaa111111", "l-1", now.Add(-time.Minute))}
	own, _, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", now))

	call(t, "POST", api+"/next", own, `{"repo":"acme/app","agent":"builder-a-s-aaaa111111"}`)
	if db.start("acme/app", "s-aaaa111111").CalledIn.IsZero() {
		t.Fatal("the call-in wasn't saved when the request returned")
	}
	c := &app.Launch.callIns
	c.mu.Lock()
	workers, queued := c.workers, len(c.queue)
	c.mu.Unlock()
	if workers != 0 || queued != 0 {
		t.Fatalf("workers %d, queued %d; want none", workers, queued)
	}
}

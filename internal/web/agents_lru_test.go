package web

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/listcache"
)

// With the start launchers full of one organization's starts, another
// organization's start's launcher kept a moment ago is not read again
// (#3508).
func TestStartLauncherEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	_, app, _ := mergeSite(t)
	now := time.Now()
	db := &countedStarts{startsDB: newStartsDB(
		launcher.Start{ID: "s-00000000a1", Repo: "acme/app", LauncherID: "l-1", At: now.Add(-time.Minute)},
	)}
	app.Launch.Store = db
	c := &app.Launch.startLaunchers
	c.m = listcache.NewLRU[string, string](3, 3, ownerOf)
	ctx := context.Background()
	if id, err := app.startLauncher(ctx, "acme/app", "s-00000000a1"); err != nil || id != "l-1" {
		t.Fatalf("launcher = %q, %v", id, err)
	}
	read := db.reads.Load()
	for i := range 5 {
		c.m.Put(callInKey("Big/one", fmt.Sprint("s-", i)), "l-9")
	}
	if id, err := app.startLauncher(ctx, "acme/app", "s-00000000a1"); err != nil || id != "l-1" {
		t.Fatalf("launcher = %q, %v", id, err)
	}
	if db.reads.Load() != read {
		t.Fatal("another organization's start was read again after the cache filled")
	}
	if c.m.Len() != 3 {
		t.Fatalf("len = %d, want 3", c.m.Len())
	}
}

// With the marks full of one organization's launchers, another
// organization's mark stays noted (#3508).
func TestNotedEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	var n noted
	n.first("other/app\x00a\x00s-1")
	for i := range notedMax + 10 {
		n.first(fmt.Sprintf("acme/r\x00a\x00s-%d", i))
	}
	if n.first("other/app\x00a\x00s-1") {
		t.Fatal("another organization's mark was forgotten")
	}
	if n.set.Len() != notedMax {
		t.Fatalf("%d marks kept, want %d", n.set.Len(), notedMax)
	}
	n.forget("other/app\x00a\x00s-1")
	if !n.first("other/app\x00a\x00s-1") {
		t.Fatal("a forgotten mark wasn't first again")
	}
}

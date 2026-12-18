package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/notify"
	"github.com/mergepace/mergepace/internal/web"
)

// Events are written at each save and come back for pages after a restart.
func TestEventsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, _, app1 := newPersister(t, url)
	p1.load(ctx)
	app1.Events.Add(events.Event{Repo: "acme/app", Kind: events.ClaimGranted, Agent: "octo/b1", Task: "#5"})
	p1.save(ctx)
	if n := len(pending(app1.Events)); n != 0 {
		t.Fatalf("%d events still pending after a save", n)
	}
	p1.save(ctx) // nothing new: nothing written twice

	p2, _, app2 := newPersister(t, url)
	p2.load(ctx)
	if r := app2.Events.Recent("acme/app", 10); len(r) != 1 || r[0].Agent != "octo/b1" {
		t.Fatalf("events after a restart: %+v", r)
	}
	if n := len(pending(app2.Events)); n != 0 {
		t.Fatal("restored events would be written again")
	}
}

// Approvals made through Mergepace survive a restart.
func TestApprovalsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, _, app1 := newPersister(t, url)
	p1.load(ctx)
	app1.Approvals.Add(approvals.Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/reviewer", At: time.Now()})
	p1.save(ctx)
	if len(app1.Approvals.Pending()) != 0 {
		t.Fatal("approval not written")
	}
	p2, _, app2 := newPersister(t, url)
	p2.load(ctx)
	if got := app2.Approvals.For("acme/app", 7, "abc"); len(got) != 1 || got[0].Agent != "octo/reviewer" {
		t.Fatalf("after a restart: %+v", got)
	}
}

// #840, item 6: a restart brings back every kept-longer event the log
// would still keep, not only the newest events.KeepLongerPerRepo: on a busy
// repository a hand-out from 2 hours ago and a CI hold from 5 hours ago
// survive.
func TestKeptLongerEventsSurviveRestartByAge(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, _, app1 := newPersister(t, url)
	p1.load(ctx)
	now := time.Now().UTC().Truncate(time.Second)
	app1.Events.Add(events.Event{At: now.Add(-5 * time.Hour), Repo: "acme/app", Kind: events.CIHoldStarted, Detail: now.Add(-5 * time.Hour).Format(time.RFC3339)})
	app1.Events.Add(events.Event{At: now.Add(-2 * time.Hour), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Agent: "octo/rev", Detail: "abc1234567890 -"})
	for i := range events.KeepLongerPerRepo + 20 {
		app1.Events.Add(events.Event{At: now.Add(-time.Hour + time.Duration(i)*time.Second), Repo: "acme/app", Kind: events.PRPushed, PR: 100 + i, Detail: "def123456789"})
	}
	p1.save(ctx)

	p2, _, app2 := newPersister(t, url)
	p2.load(ctx)
	var hold, handout bool
	for _, e := range app2.Events.KeptLonger("acme/app") {
		hold = hold || e.Kind == events.CIHoldStarted
		handout = handout || e.Kind == events.ReviewHandedOut
	}
	if !hold || !handout {
		t.Fatalf("after a restart: CI hold kept %v, hand-out kept %v", hold, handout)
	}
}

// #858: the wired server keeps notifications and follows in the database,
// so they are there after a restart; before the database is reached, the
// store says so (web.ErrNoDatabase) instead of losing them.
func TestNotificationsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	p1, _, app1 := newPersister(t, url)
	if app1.Notify != nil {
		t.Fatal("notifications on before useDatabase")
	}
	useDatabase(app1, p1)
	if _, err := app1.Notify.Items(ctx, 1, time.Time{}, 10); !errors.Is(err, web.ErrNoDatabase) {
		t.Fatalf("not connected: %v, want web.ErrNoDatabase", err)
	}
	p1.conn.Store(p1.db)
	if err := app1.Notify.AddFollow(ctx, notify.Follow{Person: 1, Login: "octo", Repo: "acme/app", PR: 7, Since: now, Ends: now.Add(notify.FollowFor)}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := app1.Notify.AddItems(ctx, []notify.Item{{Person: 1, Repo: "acme/app", PR: 7, Kind: notify.KindCIRed, Text: "Tests failed on #7.", Key: "k", At: now}}); err != nil {
		t.Fatal(err)
	}

	p2, _, app2 := newPersister(t, url)
	useDatabase(app2, p2)
	p2.conn.Store(p2.db)
	fs, err := app2.Notify.Follows(ctx, 1, now)
	if err != nil || len(fs) != 1 || fs[0].PR != 7 {
		t.Fatalf("follows after a restart: %+v, %v", fs, err)
	}
	items, err := app2.Notify.Items(ctx, 1, time.Time{}, 10)
	if err != nil || len(items) != 1 || items[0].Text != "Tests failed on #7." {
		t.Fatalf("notifications after a restart: %+v, %v", items, err)
	}
}

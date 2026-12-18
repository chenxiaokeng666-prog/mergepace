package web

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// #4557: a person's green pull request whose CI pass has left the newest
// events (a busy repository) still shows on Needs you, since its push kept
// longer. One pushed since, with no pass on that head, still doesn't.
func TestStuckNowPullBlocksPassLeftNewestEvents(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	app := h.app
	pushedAt := dispatchNow.Add(-30 * time.Hour)
	app.Events.Add(events.Event{At: pushedAt, Repo: "acme/app", Kind: events.PRPushed, PR: 5, Detail: "abc"})
	app.Events.Add(events.Event{At: pushedAt.Add(time.Minute), Repo: "acme/app", Kind: events.CIPassed, PR: 5})
	// So many newer events that PR 5's pass is no longer among the newest.
	for i := 0; i < events.KeepPerRepo+20; i++ {
		app.Events.Add(events.Event{At: dispatchNow.Add(-time.Hour + time.Duration(i)*time.Second), Repo: "acme/app", Kind: events.CIPassed, PR: 99})
	}
	// PR 6: pushed again just now, tests not passed on that head yet.
	app.Events.Add(events.Event{At: dispatchNow.Add(-time.Minute), Repo: "acme/app", Kind: events.PRPushed, PR: 6, Detail: "def"})
	for _, pr := range []int{5, 6} {
		app.keepAnswer(answer(pr, "h", github.ChecksPassing, mergerule.ReviewerAgent, false))
	}
	q := &route.Queue{PullBlocks: []route.PullBlock{
		{PR: 5, Tasks: []string{"#31"}, Author: "sjn"},
		{PR: 6, Tasks: []string{"#32"}, Author: "sjn"},
	}}
	var got []stuck.Item
	for _, it := range app.stuckNow(context.Background(), "acme/app", route.Status{}, q) {
		if it.Kind == stuck.PullBlocksTasks {
			got = append(got, it)
		}
	}
	if len(got) != 1 || got[0].Ref != "PR #5" || !got[0].Since.Equal(pushedAt) {
		t.Fatalf("items %+v, want only PR #5, since its push kept longer", got)
	}
}

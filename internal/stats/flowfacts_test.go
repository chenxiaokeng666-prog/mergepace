package stats

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// fev is an event of acme/app at at, with an ID in the order given.
func fev(id int64, at time.Time, kind string, pr int, detail string) Event {
	return Event{Event: events.Event{At: at, Repo: "acme/app", Kind: kind, PR: pr, Detail: detail}, ID: id}
}

// #6464: the flow facts roll up by UTC day from fixed events: folder waits
// from their "on" to their "off", push, merge or close (or now), on the day
// they started; repeats from another copy count once; trains by number,
// skips by code and hour, deploys by commit, test runs by run and attempt
// at their earliest start; events after now are left out.
func TestFlowDays(t *testing.T) {
	t.Parallel()
	d1 := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	d2 := d1.AddDate(0, 0, 1)
	now := d2.Add(12 * time.Hour)
	on := func(other int, folder string) string { return events.FolderWaitDetail("abc", other, folder, true) }
	off := func(other int, folder string) string { return events.FolderWaitDetail("abc", other, folder, false) }
	evs := []Event{
		// #10 waits 30 minutes behind #9 in internal/web, from 23:50: counted
		// on d1 whole; a second "on" from another copy changes nothing.
		fev(1, d1.Add(23*time.Hour+50*time.Minute), events.FolderWait, 10, on(9, "internal/web")),
		fev(2, d1.Add(23*time.Hour+55*time.Minute), events.FolderWait, 10, on(9, "internal/web")),
		fev(3, d2.Add(20*time.Minute), events.FolderWait, 10, off(9, "internal/web")),
		fev(4, d2.Add(21*time.Minute), events.FolderWait, 10, off(9, "internal/web")),
		// #11 waits from 01:00 until it merges at 02:00.
		fev(5, d2.Add(time.Hour), events.FolderWait, 11, on(9, "-")),
		fev(6, d2.Add(2*time.Hour), events.PRMerged, 11, ""),
		// #12 waits from 03:00 and still does at now (12:00).
		fev(7, d2.Add(3*time.Hour), events.FolderWait, 12, on(11, "internal/web")),
		// #13: a push ends its wait after 10 minutes; a later "off" doesn't
		// count again.
		fev(8, d2.Add(4*time.Hour), events.FolderWait, 13, on(12, "docs")),
		fev(9, d2.Add(4*time.Hour+10*time.Minute), events.PRPushed, 13, "def"),
		fev(10, d2.Add(5*time.Hour), events.FolderWait, 13, off(12, "docs")),
		// Not a wait: a Detail that isn't one.
		fev(11, d2.Add(5*time.Hour), events.FolderWait, 14, "nonsense"),

		fev(20, d2.Add(time.Hour), events.TrainFormed, 0, events.TrainFormedDetail(4, 2)),
		fev(21, d2.Add(time.Hour), events.TrainFormed, 0, events.TrainFormedDetail(4, 2)),
		fev(22, d2.Add(2*time.Hour), events.TrainFormed, 0, events.TrainFormedDetail(5, 3)),
		fev(23, d2.Add(time.Hour+5*time.Minute), events.TrainSkipped, 0, "up_to_date"),
		fev(24, d2.Add(time.Hour+50*time.Minute), events.TrainSkipped, 0, "up_to_date"),
		fev(25, d2.Add(2*time.Hour+5*time.Minute), events.TrainSkipped, 0, "up_to_date"),
		fev(26, d2.Add(2*time.Hour+5*time.Minute), events.TrainSkipped, 0, "something else"),

		fev(30, d1.Add(time.Hour), events.Deployed, 0, "aaa111"),
		fev(31, d1.Add(time.Hour), events.Deployed, 0, "aaa111"),
		fev(32, d2.Add(time.Hour), events.Deployed, 0, "bbb222"),

		fev(40, d2.Add(time.Hour), events.TestQueued, 0, events.TestQueuedDetail(7, 1, 90*time.Second)),
		fev(41, d2.Add(2*time.Hour), events.TestQueued, 0, events.TestQueuedDetail(7, 1, 900*time.Second)),
		fev(42, d2.Add(3*time.Hour), events.TestQueued, 0, events.TestQueuedDetail(7, 2, 30*time.Second)),
		fev(43, d2.Add(3*time.Hour), events.TestQueued, 0, "not one"),

		// After now: left out.
		fev(50, now.Add(time.Minute), events.Deployed, 0, "ccc333"),
		fev(51, now.Add(time.Minute), events.FolderWait, 15, on(1, "x")),
	}
	got := FlowDays("acme/app", evs, now)
	want := []FlowDay{
		{Repo: "acme/app", Date: d1, FolderWaits: 1, FolderWaitSeconds: 1800, FolderWaitLongest: 1800,
			Folders: map[string]int{"internal/web": 1}, TrainSkipped: map[string]int{}, Deploys: 1},
		{Repo: "acme/app", Date: d2, FolderWaits: 3, FolderWaitSeconds: 3600 + 9*3600 + 600, FolderWaitLongest: 9 * 3600,
			Folders: map[string]int{"-": 1, "internal/web": 1, "docs": 1}, TrainsFormed: 2,
			TrainSkipped: map[string]int{"up_to_date": 2, "unknown": 1}, Deploys: 1,
			TestRunsQueued: 2, QueuedSeconds: 120, QueuedLongest: 90},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("days:\n got %+v\nwant %+v", got, want)
	}
	if got := FlowDays("acme/app", nil, now); len(got) != 0 {
		t.Fatalf("no events: %+v", got)
	}
}

// A day's folders keep only the MaxFlowFolders with the most waits.
func TestFlowDaysFolderCap(t *testing.T) {
	t.Parallel()
	d := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	var evs []Event
	for i := range MaxFlowFolders + 5 {
		evs = append(evs, fev(int64(i+1), d.Add(time.Duration(i)*time.Minute), events.FolderWait, 100+i,
			events.FolderWaitDetail("abc", 1, "dir"+string(rune('a'+i)), true)))
	}
	evs = append(evs, fev(99, d.Add(time.Hour), events.FolderWait, 999, events.FolderWaitDetail("abc", 1, "diry", true)))
	got := FlowDays("acme/app", evs, d.Add(2*time.Hour))
	if len(got) != 1 || got[0].FolderWaits != MaxFlowFolders+6 || len(got[0].Folders) != MaxFlowFolders || got[0].Folders["diry"] != 2 {
		t.Fatalf("cap: %+v", got)
	}
}

// flowStore is a fakeStore that keeps flow facts days.
type flowStore struct {
	*fakeStore
	mu   sync.Mutex
	days []FlowDay
	fail error
}

func (f *flowStore) SaveFlowDays(_ context.Context, _ string, days []FlowDay, _ time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.days = append(f.days, days...)
	return nil
}

// #6464: each refresh saves the flow facts of today and yesterday with the
// other rows, when the store keeps them; a failed save fails the refresh,
// so it is tried again.
func TestRefreshSavesFlowDays(t *testing.T) {
	t.Parallel()
	today := time.Date(wnow.Year(), wnow.Month(), wnow.Day(), 0, 0, 0, 0, time.UTC)
	fs := &flowStore{fakeStore: &fakeStore{evs: map[string][]Event{"acme/app": {
		fev(1, today.AddDate(0, 0, -2).Add(time.Hour), events.Deployed, 0, "old"),
		fev(2, today.AddDate(0, 0, -1).Add(time.Hour), events.Deployed, 0, "aaa"),
		fev(3, today.Add(time.Hour), events.Deployed, 0, "bbb"),
	}}}}
	w, _ := newWorker(fs.fakeStore)
	w.Store = fs
	ctx := context.Background()
	if err := w.Refresh(ctx, "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	fs.mu.Lock()
	got := fs.days
	fs.mu.Unlock()
	if len(got) != 2 || !got[0].Date.Equal(today.AddDate(0, 0, -1)) || !got[1].Date.Equal(today) || got[0].Deploys != 1 || got[1].Deploys != 1 {
		t.Fatalf("saved %+v", got)
	}
	fs.mu.Lock()
	fs.fail = errors.New("database down")
	fs.mu.Unlock()
	if err := w.Refresh(ctx, "acme/app", wnow); err == nil {
		t.Fatal("a failed flow save didn't fail the refresh")
	}
}

package stats

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/usage"
)

func TestComputeFillsAgentsAndHostReviews(t *testing.T) {
	t.Parallel()
	const day = 24 * 60
	f := new(fixture).
		// 1 Nov: older than the window (yesterday and today only).
		withAgent(0, events.ClaimGranted, "octo/old-s-1111", 0, "#1", "").
		withAgent(1, events.Review, "Reviewer-Old", 5, "", "approved abc").
		// 2 Nov (yesterday).
		withAgent(day+60, events.ClaimGranted, "octo/yes-s-2222", 0, "#2", "").
		withAgent(day+61, events.Review, "Reviewer-Y", 6, "", "approved abc").
		// 3 Nov (today).
		withAgent(2*day+60, events.ClaimGranted, "octo/tod-s-3333", 0, "#3", "").
		withAgent(2*day+61, events.Review, "Reviewer-T", 7, "", "changes_asked abc")
	got := Compute("acme/app", f.evs, nil, nil, at(2*day+120))

	var agents, reviews []string
	for _, a := range got.Agents {
		agents = append(agents, fmt.Sprintf("%s %s %d", a.Date.Format("01-02"), a.Agent, a.TasksTaken))
	}
	for _, h := range got.HostReviews {
		reviews = append(reviews, fmt.Sprintf("%s %s %d %d", h.Date.Format("01-02"), h.Account, h.Approved, h.ChangesAsked))
	}
	slices.Sort(agents)
	slices.Sort(reviews)
	if want := []string{"11-02 octo/yes 1", "11-03 octo/tod 1"}; !slices.Equal(agents, want) {
		t.Errorf("Agents = %v, want %v", agents, want)
	}
	if want := []string{"11-02 reviewer-y 1 0", "11-03 reviewer-t 0 1"}; !slices.Equal(reviews, want) {
		t.Errorf("HostReviews = %v, want %v", reviews, want)
	}
}

func TestComputeFirstKeptDayIsUTCBehindUTC(t *testing.T) {
	t.Parallel()
	const day = 24 * 60
	pst := time.FixedZone("PST", -8*60*60)
	// 20:00 PST on 2 Nov is 04:00 UTC on 3 Nov: the first kept day is 2 Nov
	// (UTC), not 1 Nov, which the events read (the last 48 hours) cover only
	// from 04:00 UTC.
	now := time.Date(2026, 11, 2, 20, 0, 0, 0, pst)
	f := new(fixture).
		// 1 Nov 10:00 UTC: a partly read day, which must not be kept.
		withAgent(60, events.ClaimGranted, "octo/part-s-1111", 0, "#1", "").
		// 2 Nov 10:00 UTC: a fully read day, kept.
		withAgent(day+60, events.ClaimGranted, "octo/full-s-2222", 0, "#2", "")
	got := Compute("acme/app", f.evs, nil, nil, now)
	for _, a := range got.Agents {
		if a.Date.Before(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)) {
			t.Errorf("kept agent row for %s on %s, before the first fully read day", a.Agent, a.Date.Format("01-02"))
		}
	}
	var names []string
	for _, a := range got.Agents {
		names = append(names, a.Agent)
	}
	if want := []string{"octo/full"}; !slices.Equal(names, want) {
		t.Errorf("Agents = %v, want %v", names, want)
	}
	if since := now.Add(-Recent); since.After(time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("events are read from %s, after the first kept day starts", since.UTC())
	}
}

func TestRefreshSavesRunsFromStarts(t *testing.T) {
	t.Parallel()
	ev := func(m int, kind, agent string) Event {
		return Event{ID: int64(m + 1000), Event: events.Event{At: wnow.Add(time.Duration(m) * time.Minute), Repo: "acme/app", Kind: kind, Agent: agent, Task: "#1"}}
	}
	f := &fakeStore{evs: map[string][]Event{"acme/app": {
		ev(-120, events.TaskAsked, "x/b-s-7f3c01a9b2"),
		ev(-119, events.ClaimGranted, "x/b-s-7f3c01a9b2"),
		ev(-60, events.TaskAsked, "x/loop"),
		// Two days ago: the run isn't saved again.
		ev(-3*24*60, events.TaskAsked, "x/loop"),
	}}}
	w, _ := newWorker(f)
	var asked time.Time
	w.Starts = func(_ context.Context, repo string, since time.Time) ([]StartInfo, error) {
		asked = since
		return []StartInfo{
			{ID: "s-7f3c01a9b2", Repo: repo, Role: RoleBuilder, Started: wnow.Add(-121 * time.Minute)},
			{ID: "s-0000aaaa11", Repo: repo, Role: RoleReviewer, Started: wnow.Add(-30 * time.Minute)},
		}, nil
	}
	if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	if want := wnow.Add(-Recent - RunLimit); !asked.Equal(want) {
		t.Errorf("starts read since %v, want %v", asked, want)
	}
	if len(f.saved) != 1 {
		t.Fatalf("saved %d times", len(f.saved))
	}
	rows := f.saved[0]
	var ids []string
	for _, r := range rows.Runs {
		ids = append(ids, fmt.Sprintf("%s did=%v silent=%v", r.ID, r.DidSomething, r.Silent))
	}
	want := []string{"s-7f3c01a9b2 did=true silent=false", "x/loop@2026-11-06T11:00:00Z did=false silent=false", "s-0000aaaa11 did=false silent=true"}
	if !slices.Equal(ids, want) {
		t.Errorf("runs = %v, want %v", ids, want)
	}
	var today *Day
	for i := range rows.Days {
		if rows.Days[i].Date.Equal(dayOf(wnow)) {
			today = &rows.Days[i]
		}
	}
	if today == nil {
		t.Fatalf("no row for today in %+v", rows.Days)
	}
	if got, want := today.RunCounts, (RunCounts{Runs: 3, RunsIdle: 1, RunsSilent: 1, ReviewerRuns: 1}); got != want {
		t.Errorf("today's runs = %+v, want %+v", got, want)
	}
	if len(rows.AgentRuns) != 2 {
		t.Errorf("agent runs = %+v, want x/b and x/loop", rows.AgentRuns)
	}

	f2 := &fakeStore{evs: f.evs}
	w2, _ := newWorker(f2)
	w2.Starts = func(context.Context, string, time.Time) ([]StartInfo, error) { return nil, errors.New("down") }
	if err := w2.Refresh(context.Background(), "acme/app", wnow); err == nil || len(f2.saved) != 0 {
		t.Errorf("a failed starts read: err %v, saved %d; want an error and nothing saved", err, len(f2.saved))
	}
}

// A Detail closed with "estimate none" reads as no estimate, and a session
// name before it that looks like an estimate isn't read as one.
func TestCutEstimateNone(t *testing.T) {
	t.Parallel()
	forged := "from x; estimate 1 1 1 good 1"
	for _, detail := range []string{forged, "", "from a"} {
		d := NoEstimateDetail(detail)
		if _, rest, ok := CutEstimate(d); ok || rest != detail {
			t.Errorf("CutEstimate(%q) = %q, %v; want %q and no estimate", d, rest, ok, detail)
		}
	}
}

func TestLateEventDoesNotMoveNoticedDay(t *testing.T) {
	t.Parallel()
	read := wnow.Add(-time.Minute)
	f, w := openWorld(read, nil)
	ctx := context.Background()
	if err := w.Refresh(ctx, "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	// Mergepace keeps seeing the pull request (a merge check) after it was
	// noticed, and the list is read again on the next UTC day.
	later := wnow.Add(26 * time.Hour)
	f.evs["acme/app"] = append(f.evs["acme/app"], Event{ID: 99, Event: events.Event{At: wnow.Add(time.Hour), Repo: "acme/app", Kind: events.MergeCheck, PR: 5, Detail: "success"}})
	w.OpenAt = func(string) (time.Time, bool) { return later.Add(-time.Minute), true }
	if err := w.Refresh(ctx, "acme/app", later); err != nil {
		t.Fatal(err)
	}
	r := f.saved[1]
	if len(r.Pulls) != 1 || !r.Pulls[0].Ended.Equal(read) {
		t.Fatalf("ended = %+v, want the first noticed time %v", r.Pulls, read)
	}
	if len(r.Incomplete) != 1 {
		t.Errorf("incomplete = %v, want only the first day", r.Incomplete)
	}
}

func TestEndedRuns(t *testing.T) {
	t.Parallel()
	start := wnow.Add(-6 * time.Hour)
	at := func(m int) time.Time { return start.Add(time.Duration(m) * time.Minute) }
	ev := func(m int, kind, agent, task, detail string) Event {
		return Event{ID: int64(m + 1), Event: events.Event{At: at(m), Repo: "acme/app", Kind: kind, Agent: agent, Task: task, Detail: detail}}
	}
	in := UsageInputs{
		Starts: []usage.Start{
			// Released its claim at 60 and made no call since: ended.
			{ID: "s-a001", Started: start, CalledIn: at(1), Fire: "sent"},
			// Called after releasing its claim (at 320): not 3 hours yet.
			{ID: "s-a002", Started: start, CalledIn: at(1), Fire: "sent"},
			// Still holds its claim: not ended, however quiet.
			{ID: "s-a003", Started: start, CalledIn: at(1), Fire: "pending"},
			// Its claim was taken over at 100: ended 30 minutes later.
			{ID: "s-a004", Started: start, CalledIn: at(2), Fire: "sent"},
			// A reviewer: no claim, last call at 10 (a snapshot report).
			{ID: "s-a005", Started: start, Fire: "sent"},
			// Never called in: not working.
			{ID: "S-A006", Started: wnow.Add(-11 * time.Minute), Fire: "pending"},
			// Never called in, but only 5 minutes old.
			{ID: "s-a007", Started: wnow.Add(-5 * time.Minute), Fire: "sent"},
			// Refused by its launcher: ended with that answer.
			{ID: "s-a008", Started: start, Fire: "limited"},
			{ID: "s-a009", Started: start, Fire: "failed"},
		},
		Reports: []usage.StoredReport{{Report: usage.Report{StartID: "s-a005", Kind: "snapshot"}, ReceivedAt: at(10)}},
	}
	evs := []Event{
		ev(5, events.ClaimGranted, "octo/builder-s-a001", "#1", ""),
		ev(60, events.ClaimReleased, "octo/builder-s-a001", "#1", ""),
		ev(6, events.ClaimGranted, "builder-s-a002", "#2", ""),
		ev(70, events.ClaimDone, "", "#2", ""),
		ev(320, events.TaskAsked, "builder-s-a002", "", "no_free_task"),
		ev(7, events.ClaimGranted, "builder-s-a003", "#3", ""),
		ev(8, events.ClaimGranted, "builder-s-a004", "#4", ""),
		ev(100, events.ClaimGranted, "someone-else", "#4", ""),
	}
	got := EndedRuns(in, evs, wnow)
	want := []RunEnd{{StartID: "s-a001"}, {StartID: "s-a004"}, {StartID: "s-a005"}, {StartID: "S-A006", NeverCalled: true}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("EndedRuns = %+v\nwant %+v", got, want)
	}
}

// fakeRunEnds is a UsageStore that also ends runs.
type fakeRunEnds struct {
	in   UsageInputs
	mu   sync.Mutex
	ends [][]RunEnd
	fail error
}

func (f *fakeRunEnds) UsageInputs(context.Context, string, time.Time) (UsageInputs, error) {
	return f.in, nil
}
func (f *fakeRunEnds) SaveUsage(context.Context, UsageRows) error { return nil }
func (f *fakeRunEnds) EndRuns(_ context.Context, repo string, ends []RunEnd, now time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ends = append(f.ends, ends)
	return f.fail
}

func TestRefreshEndsRuns(t *testing.T) {
	f := &fakeStore{evs: map[string][]Event{}}
	w, _ := newWorker(f)
	u := &fakeRunEnds{in: UsageInputs{Starts: []usage.Start{
		{ID: "s-b1", Started: wnow.Add(-time.Hour), Fire: "pending"},
		{ID: "s-b2", Started: wnow.Add(-time.Minute), Fire: "sent"},
	}}}
	w.Usage = u
	if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
		t.Fatal(err)
	}
	if want := [][]RunEnd{{{StartID: "s-b1", NeverCalled: true}}}; !reflect.DeepEqual(u.ends, want) {
		t.Errorf("ends = %+v, want %+v", u.ends, want)
	}
	// With none ended the store is still asked (its backstop), and its
	// failure is the refresh's.
	u.in.Starts, u.fail = nil, errors.New("database down")
	if err := w.Refresh(context.Background(), "acme/app", wnow); err == nil || len(u.ends) != 2 || u.ends[1] != nil {
		t.Errorf("refresh = %v, ends = %+v; want the store asked with none, and its error", err, u.ends)
	}
}

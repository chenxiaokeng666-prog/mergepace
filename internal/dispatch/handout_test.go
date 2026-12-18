package dispatch

import (
	"runtime"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

func TestReviewParallel(t *testing.T) {
	for in, want := range map[int]int{0: 2, 1: 1, 2: 2, 6: 6, 50: 50, 51: 2, 99: 2, -1: 2} {
		if got := ReviewParallel(in); got != want {
			t.Errorf("ReviewParallel(%d) = %d, want %d", in, got, want)
		}
	}
}

func TestHandoutEventRoundTrip(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for _, h := range []Handout{
		{PR: 7, Head: "abc1234567890", Agent: "octo/rev-s-1a2b", StartID: "s-1a2b", At: at},
		{PR: 8, Head: "def1234567890", Agent: "octo/rev", At: at},
		{PR: 9, Head: "fed1234567890", StartID: "s-9f", At: at},
	} {
		e := HandoutEvent("acme/app", h)
		if e.Kind != EventReviewHandedOut || e.Repo != "acme/app" {
			t.Fatalf("event = %+v", e)
		}
		got, ok := parseHandout(e)
		if !ok || got != h {
			t.Errorf("parseHandout(%+v) = %+v, %v; want %+v", e, got, ok, h)
		}
	}
	for _, e := range []events.Event{
		{Kind: EventReviewHandedOut, PR: 0, Detail: "abc s-1"},
		{Kind: EventReviewHandedOut, PR: 1, Detail: "abc"},
		{Kind: EventReviewHandedOut, PR: 1, Detail: " s-1"},
		{Kind: events.Approved, PR: 1, Detail: "abc s-1"},
	} {
		if _, ok := parseHandout(e); ok {
			t.Errorf("parseHandout(%+v) is ok, want not", e)
		}
	}
}

func TestLiveHandouts(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) time.Time { return now.Add(-d) }
	const head7, head8 = "aaaaaaaaaaaa1111", "bbbbbbbbbbbb2222"
	hand := func(pr int, head, agent, start string, at time.Time) events.Event {
		return HandoutEvent("acme/app", Handout{PR: pr, Head: head, Agent: agent, StartID: start, At: at})
	}
	type want struct {
		pr    int
		agent string
	}
	tests := []struct {
		name string
		evs  []events.Event
		want []want
	}{
		{"open while under 30 minutes", []events.Event{hand(7, head7, "rev", "", ago(HandoutIdle-time.Second))}, []want{{7, "rev"}}},
		{"ends after 30 minutes with no verdict", []events.Event{hand(7, head7, "rev", "", ago(HandoutIdle))}, nil},
		{"an approval through Mergepace on the head ends it", []events.Event{
			{At: ago(time.Minute), Kind: events.Approved, PR: 7, Agent: "rev", Detail: head7},
			hand(7, head7, "rev", "", ago(5*time.Minute)),
		}, nil},
		{"a review asking for changes on the head ends it", []events.Event{
			{At: ago(time.Minute), Kind: events.Review, PR: 7, Agent: "rev", Detail: "changes_asked " + head7[:12]},
			hand(7, head7, "rev", "", ago(5*time.Minute)),
		}, nil},
		{"a verdict on an older head doesn't end it", []events.Event{
			{At: ago(time.Minute), Kind: events.Review, PR: 7, Agent: "rev", Detail: "approved cccccccccccc"},
			hand(7, head7, "rev", "", ago(5*time.Minute)),
		}, []want{{7, "rev"}}},
		{"a verdict from before the hand-out doesn't end it", []events.Event{
			hand(7, head7, "rev", "", ago(5*time.Minute)),
			{At: ago(10 * time.Minute), Kind: events.Approved, PR: 7, Agent: "other", Detail: head7},
		}, []want{{7, "rev"}}},
		{"one at a time: a run's newer hand-out ends its older one", []events.Event{
			hand(8, head8, "rev-s-1a", "s-1a", ago(time.Minute)),
			hand(7, head7, "", "s-1a", ago(5*time.Minute)),
		}, []want{{8, "rev-s-1a"}}},
		{"a head handed to another run is that run's", []events.Event{
			hand(7, head7, "rev-2", "", ago(time.Minute)),
			hand(7, head7, "rev-1", "", ago(5*time.Minute)),
		}, []want{{7, "rev-2"}}},
		{"two runs, two heads", []events.Event{
			hand(8, head8, "rev-2", "", ago(time.Minute)),
			hand(7, head7, "", "s-1a", ago(5*time.Minute)),
		}, []want{{8, "rev-2"}, {7, ""}}},
		{"other events are ignored", []events.Event{{At: ago(time.Minute), Kind: events.CanMerge, PR: 7, Agent: "rev", Detail: "not_yet"}}, nil},
		// #761, item 1: the run's final report ends its hand-outs.
		{"the start's run ended", []events.Event{
			HandoutEndEvent("acme/app", HandoutEnd{StartID: "s-1a", Why: EndRunEnded, At: ago(time.Minute)}),
			hand(8, head8, "rev-2", "", ago(5*time.Minute)),
			hand(7, head7, "", "s-1a", ago(5*time.Minute)),
		}, []want{{8, "rev-2"}}},
		{"a session's run ended, by agent name", []events.Event{
			HandoutEndEvent("acme/app", HandoutEnd{Agent: "REV-2", Why: EndRunEnded, At: ago(time.Minute)}),
			hand(8, head8, "rev-2", "", ago(5*time.Minute)),
			hand(7, head7, "rev-2-s-1a", "s-1a", ago(5*time.Minute)),
		}, []want{{7, "rev-2-s-1a"}}},
		{"an end from before the hand-out doesn't end it", []events.Event{
			hand(7, head7, "", "s-1a", ago(time.Minute)),
			HandoutEndEvent("acme/app", HandoutEnd{StartID: "s-1a", Why: EndRunEnded, At: ago(5 * time.Minute)}),
		}, []want{{7, ""}}},
		{"a refused start gives its head back", []events.Event{
			HandoutEndEvent("acme/app", HandoutEnd{PR: 7, Head: head7, StartID: "s-1a", Why: EndNotStarted, At: ago(time.Minute)}),
			hand(7, head7, "", "s-1a", ago(time.Minute)),
		}, nil},
		{"an end for another head of the run doesn't end it", []events.Event{
			HandoutEndEvent("acme/app", HandoutEnd{PR: 8, Head: head8, StartID: "s-1a", Why: EndNotStarted, At: ago(time.Minute)}),
			hand(7, head7, "", "s-1a", ago(5*time.Minute)),
		}, []want{{7, ""}}},
		// #761, item 5: merged, closed or pushed to.
		{"merged", []events.Event{{At: ago(time.Minute), Kind: events.PRMerged, PR: 7}, hand(7, head7, "rev", "", ago(5*time.Minute))}, nil},
		{"closed", []events.Event{{At: ago(time.Minute), Kind: events.PRClosed, PR: 7}, hand(7, head7, "rev", "", ago(5*time.Minute))}, nil},
		{"a new head", []events.Event{{At: ago(time.Minute), Kind: events.PRPushed, PR: 7, Detail: "cccccccccccc"}, hand(7, head7, "rev", "", ago(5*time.Minute))}, nil},
		{"the push of the head itself doesn't end it", []events.Event{{At: ago(time.Minute), Kind: events.PRPushed, PR: 7, Detail: head7[:12]}, hand(7, head7, "rev", "", ago(5*time.Minute))}, []want{{7, "rev"}}},
		{"another pull request merged", []events.Event{{At: ago(time.Minute), Kind: events.PRMerged, PR: 8}, hand(7, head7, "rev", "", ago(5*time.Minute))}, []want{{7, "rev"}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := LiveHandouts(tc.evs, now)
			if len(got) != len(tc.want) {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
			for i, w := range tc.want {
				if got[i].PR != w.pr || got[i].Agent != w.agent {
					t.Errorf("got[%d] = %+v, want %+v", i, got[i], w)
				}
			}
		})
	}
}

// #761, item 4: with LiveHandoutsCounting, only reviews from accounts the
// merge rules count end a hand-out; approvals through Mergepace always do.
func TestLiveHandoutsCounting(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	const head = "aaaaaaaaaaaa1111"
	hand := HandoutEvent("acme/app", Handout{PR: 7, Head: head, StartID: "s-1a", At: now.Add(-5 * time.Minute)})
	review := func(by string) events.Event {
		return events.Event{At: now.Add(-time.Minute), Kind: events.Review, PR: 7, Agent: by, Detail: "approved " + head[:12]}
	}
	// The review's pull request is passed on (#2124): a maintainer's
	// review of another pull request it built doesn't count here.
	writers := func(login string, pr int) bool { return login == "maintainer" && pr == 7 }
	if got := LiveHandoutsCounting([]events.Event{review("passer-by"), hand}, now, writers); len(got) != 1 {
		t.Fatalf("a drive-by review ended it: %+v", got)
	}
	if got := LiveHandoutsCounting([]events.Event{review("maintainer"), hand}, now, writers); len(got) != 0 {
		t.Fatalf("a writer's review didn't end it: %+v", got)
	}
	if got := LiveHandoutsCounting([]events.Event{review("maintainer"), hand}, now, func(login string, pr int) bool { return login == "maintainer" && pr != 7 }); len(got) != 1 {
		t.Fatalf("a review that doesn't count on its pull request ended it: %+v", got)
	}
	none := func(string, int) bool { return false }
	approved := events.Event{At: now.Add(-time.Minute), Kind: events.Approved, PR: 7, Agent: "octo/rev-s-1a", Detail: head}
	if got := LiveHandoutsCounting([]events.Event{approved, hand}, now, none); len(got) != 0 {
		t.Fatalf("an approval through Mergepace didn't end it: %+v", got)
	}
	if got := LiveHandouts([]events.Event{review("passer-by"), hand}, now); len(got) != 0 {
		t.Fatalf("LiveHandouts counts every review: %+v", got)
	}
}

func TestHandoutEndEventRoundTrip(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for _, x := range []HandoutEnd{
		{PR: 7, Head: "abc1234567890", StartID: "s-1a2b", Why: EndNotStarted, At: at},
		{Agent: "octo/rev", Why: EndRunEnded, At: at},
		{StartID: "s-1a2b", Why: EndRunEnded, At: at},
	} {
		got, ok := parseHandoutEnd(HandoutEndEvent("acme/app", x))
		if !ok || got != x {
			t.Errorf("round trip of %+v: %+v, %v", x, got, ok)
		}
	}
	for _, e := range []events.Event{
		{Kind: events.ReviewHandoutEnded, Detail: "- - run_ended"}, // names no run
		{Kind: events.ReviewHandoutEnded, Detail: "abc"},
		{Kind: events.ReviewHandedOut, Detail: "abc s-1"},
	} {
		if _, ok := parseHandoutEnd(e); ok {
			t.Errorf("parseHandoutEnd(%+v) is ok, want not", e)
		}
	}
}

func TestHandedHeads(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	got := HandedHeads([]events.Event{HandoutEvent("acme/app", Handout{PR: 7, Head: "ABC", StartID: "s-1", At: at})})
	if !got[HeadKey(7, "abc")] || got[HeadKey(8, "abc")] || len(got) != 1 {
		t.Errorf("HandedHeads = %v", got)
	}
}

// GaveVerdict matches a verdict on the same head by the same run: by start
// ID for a start, by agent name otherwise.
func TestGaveVerdict(t *testing.T) {
	const head = "abc1234567890def"
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	approved := func(agent, commit string, pr int) events.Event {
		return events.Event{At: at, Repo: "acme/app", Kind: events.Approved, PR: pr, Agent: agent, Detail: commit}
	}
	start := Handout{PR: 8, Head: head, Agent: "octo/reviewer-s-00000000a1", StartID: "s-00000000a1"}
	named := Handout{PR: 8, Head: head, Agent: "octo/reviewer-1"}
	for _, c := range []struct {
		name string
		h    Handout
		e    events.Event
		want bool
	}{
		{"start approved", start, approved("octo/reviewer-s-00000000a1", head, 8), true},
		{"start, other base name", start, approved("bot/x-s-00000000a1", head, 8), true},
		{"other start", start, approved("octo/reviewer-s-00000000a2", head, 8), false},
		{"start, name without ID", start, approved("octo/reviewer", head, 8), false},
		{"name approved", named, approved("Octo/Reviewer-1", head, 8), true},
		{"other name", named, approved("octo/reviewer-2", head, 8), false},
		{"other head", named, approved("octo/reviewer-1", "fff1234567890", 8), false},
		{"other pull request", named, approved("octo/reviewer-1", head, 9), false},
		{"review asking for changes", named, events.Event{At: at, Kind: events.Review, PR: 8, Agent: "octo/reviewer-1", Detail: "changes_requested " + head[:12]}, true},
	} {
		if got := GaveVerdict([]events.Event{c.e}, c.h); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

// The hand-out lock is per repository: a repository's lock doesn't hold up
// another's, and an entry is dropped once nobody holds or waits for it.
func TestHandoutLocksPerRepo(t *testing.T) {
	t.Parallel()
	// A goroutine waiting for a sync.Mutex is not blocked as far as a
	// synctest bubble can tell, so this test waits on events, not a clock.
	var l repoLocks
	unlockA := l.lock("acme/app")
	done := make(chan struct{})
	go func() {
		unlock := l.lock("acme/other") // not held up by acme/app
		unlock()
		close(done)
	}()
	<-done // a lock that waited for acme/app's would hang here: the test's own limit ends it
	got := make(chan struct{})
	go func() {
		unlock := l.lock("ACME/App") // the same repository: waits
		close(got)
		unlock()
	}()
	// Wait until it has asked: the entry counts the holder and the waiter.
	users := func() int {
		l.mu.Lock()
		defer l.mu.Unlock()
		if e := l.locks["acme/app"]; e != nil {
			return e.users
		}
		return 0
	}
	for users() < 2 {
		runtime.Gosched()
	}
	select {
	case <-got:
		t.Fatal("ACME/App took acme/app's lock while it was held")
	default:
	}
	unlockA()
	<-got
	for l.size() != 0 { // the waiter gives its lock back and the entry goes
		runtime.Gosched()
	}
}

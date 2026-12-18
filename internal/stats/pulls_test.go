package stats

import (
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

const day = 24 * 60 // minutes

// rowOf describes the parts of a Pull a test checks, in one line.
func rowOf(p Pull) string {
	ended := "-"
	if !p.Ended.IsZero() {
		ended = fmt.Sprint(int(p.Ended.Sub(t0) / time.Minute))
	}
	return fmt.Sprintf("#%d %s opened %d ended %s commits %d/%d/%d reviewed %v asked %d stopped %d redone %v reopened %v broke %v",
		p.PR, p.Outcome, int(p.Opened.Sub(t0)/time.Minute), ended, p.Commits, p.CommitsWithResults, p.CommitsFailed,
		p.Reviewed, p.ChangesAsked, p.TestsStopped, p.Redone, p.Reopened, p.BrokeMain)
}

func TestPulls(t *testing.T) {
	for _, c := range []struct {
		name string
		f    *fixture
		now  int
		want []string
	}{
		{"two pushes, one commit failing, one without results", new(fixture).
			add(0, events.PROpened, 10, "#1", "agent x").
			add(1, PRPhase, 10, "", "tests aaaaaaaaaaaa 0 default").
			add(5, events.CIFailed, 10, "", "test").
			add(6, PRPhase, 10, "", "tests_failed aaaaaaaaaaaa 0 default").
			add(10, PRPushed, 10, "", "bbbbbbbbbbbb").
			add(15, events.CIPassed, 10, "", "test").
			add(15, events.CIPassed, 10, "", "lint").
			add(20, PRPushed, 10, "", "cccccccccccc").
			add(30, events.PRMerged, 10, "#1", "agent x"),
			60, []string{"#10 merged opened 0 ended 30 commits 3/2/1 reviewed false asked 0 stopped 0 redone false reopened false broke false"}},
		{"reviewed: changes asked, then approved", new(fixture).
			add(0, events.PROpened, 10, "#1", "agent x").
			add(1, PRPhase, 10, "", "review_agent aaaaaaaaaaaa 0 default").
			add(5, Review, 10, "", "changes_asked aaaaaaaaaaaa").
			add(5, PRPhase, 10, "", "changes_asked aaaaaaaaaaaa 0 default").
			add(10, PRPushed, 10, "", "bbbbbbbbbbbb").
			add(12, Review, 10, "", "approved bbbbbbbbbbbb").
			add(12, PRPhase, 10, "", "ready bbbbbbbbbbbb 0 default").
			add(15, events.PRMerged, 10, "#1", "agent x"),
			60, []string{"#10 merged opened 0 ended 15 commits 2/0/0 reviewed true asked 1 stopped 0 redone false reopened false broke false"}},
		{"changes asked by review only (no phase recorded)", new(fixture).
			add(0, events.PROpened, 10, "", "agent x").
			add(5, Review, 10, "", "changes_asked aaaaaaaaaaaa").
			add(6, Review, 10, "", "changes_asked aaaaaaaaaaaa"). // the same head again
			add(10, PRPushed, 10, "", "bbbbbbbbbbbb").
			add(11, Review, 10, "", "changes_asked bbbbbbbbbbbb"),
			60, []string{"#10 open opened 0 ended - commits 2/0/0 reviewed true asked 2 stopped 0 redone false reopened false broke false"}},
		{"approved without changes asked", new(fixture).
			add(0, events.PROpened, 10, "", "agent x").
			add(5, Review, 10, "", "approved aaaaaaaaaaaa"),
			60, []string{"#10 open opened 0 ended - commits 1/0/0 reviewed true asked 0 stopped 0 redone false reopened false broke false"}},
		{"approved through Mergepace only (approve_pr, #2756)", new(fixture).
			add(0, events.PROpened, 10, "", "agent x").
			add(5, events.Approved, 10, "", "aaaaaaaaaaaa"),
			60, []string{"#10 open opened 0 ended - commits 1/0/0 reviewed true asked 0 stopped 0 redone false reopened false broke false"}},
		{"closed, then redone within 7 days", new(fixture).
			add(0, events.PROpened, 10, "#1", "agent x").
			add(10, events.PRClosed, 10, "#1", "agent x").
			add(10+7*day, events.PROpened, 11, "#1", "agent x"),
			8 * day, []string{
				"#10 closed opened 0 ended 10 commits 1/0/0 reviewed false asked 0 stopped 0 redone true reopened false broke false",
				fmt.Sprintf("#11 open opened %d ended - commits 1/0/0 reviewed false asked 0 stopped 0 redone false reopened false broke false", 10+7*day),
			}},
		{"closed, a new pull request 8 days later: not redone", new(fixture).
			add(0, events.PROpened, 10, "#1", "agent x").
			add(10, events.PRClosed, 10, "#1", "agent x").
			add(10+8*day, events.PROpened, 11, "#1", "agent x"),
			9 * day, []string{
				"#10 closed opened 0 ended 10 commits 1/0/0 reviewed false asked 0 stopped 0 redone false reopened false broke false",
				fmt.Sprintf("#11 open opened %d ended - commits 1/0/0 reviewed false asked 0 stopped 0 redone false reopened false broke false", 10+8*day),
			}},
		{"reopened, then merged", new(fixture).
			add(0, events.PROpened, 10, "#1", "agent x").
			add(10, events.PRClosed, 10, "#1", "agent x").
			add(20, events.PRReopened, 10, "#1", "agent x").
			add(30, events.PRMerged, 10, "#1", "agent x"),
			60, []string{"#10 merged opened 0 ended 30 commits 1/0/0 reviewed false asked 0 stopped 0 redone false reopened true broke false"}},
		{"closed twice: ends at the last close", new(fixture).
			add(0, events.PROpened, 10, "", "agent x").
			add(10, events.PRClosed, 10, "", "agent x").
			add(20, events.PRReopened, 10, "", "agent x").
			add(30, events.PRClosed, 10, "", "agent x"),
			60, []string{"#10 closed opened 0 ended 30 commits 1/0/0 reviewed false asked 0 stopped 0 redone false reopened true broke false"}},
		{"a stopped test run and a merge that broke main", new(fixture).
			add(0, events.PROpened, 10, "", "agent x").
			add(3, TestsCancelled, 10, "", "test suite 2.5").
			add(5, events.PRMerged, 10, "", "agent x").
			add(9, MainRed, 10, "", "aaaaaaaaaaaa"),
			60, []string{"#10 merged opened 0 ended 5 commits 1/0/0 reviewed false asked 0 stopped 1 redone false reopened false broke true"}},
		{"events after now are left out", new(fixture).
			add(0, events.PROpened, 10, "", "agent x").
			add(70, events.PRMerged, 10, "", "agent x"),
			60, []string{"#10 open opened 0 ended - commits 1/0/0 reviewed false asked 0 stopped 0 redone false reopened false broke false"}},
	} {
		now := at(c.now)
		rows := Pulls(c.f.evs, Timeline(c.f.evs, now), now)
		if len(rows) != len(c.want) {
			t.Errorf("%s: %d rows, want %d", c.name, len(rows), len(c.want))
			continue
		}
		for i, w := range c.want {
			if got := rowOf(rows[i]); got != w {
				t.Errorf("%s:\n got  %s\n want %s", c.name, got, w)
			}
		}
	}
}

// A row's seconds and starts per part are its timeline's.
func TestPullsPartTimes(t *testing.T) {
	f := new(fixture).
		add(0, events.ClaimGranted, 0, "#1", "").
		add(10, events.PROpened, 10, "#1", "agent x").
		add(11, PRPhase, 10, "", "review_agent aaaaaaaaaaaa 0 default").
		add(20, PRPushed, 10, "", "bbbbbbbbbbbb").
		add(25, PRPhase, 10, "", "review_agent bbbbbbbbbbbb 0 default").
		add(40, events.PRMerged, 10, "#1", "agent x")
	rows := Pulls(f.evs, Timeline(f.evs, at(60)), at(60))
	p := rows[0]
	if p.Seconds[PartWorking] != 600 || p.Seconds[PartTests] != 60+300 || p.Seconds[PartReviewAgent] != 540+900 ||
		p.Started[PartTests] != 2 || p.Started[PartReviewAgent] != 2 || p.Agent != "" || p.Task != "#1" {
		t.Fatalf("row: %+v", p)
	}
}

// Flags count on the day the pull request ended, test runs on the day of
// the event, and only for agent pull requests.
func TestAddCounts(t *testing.T) {
	// t0 is 09:00 on 1 November: 900 minutes later is the next day.
	f := new(fixture).
		add(0, events.PROpened, 10, "", "agent x").
		add(1, PRPhase, 10, "", "changes_asked aaaaaaaaaaaa 0 default").
		add(2, events.CIFailed, 10, "", "test").
		add(3, TestsCancelled, 10, "", "test 12.5").
		add(10, PRPushed, 10, "", "bbbbbbbbbbbb").
		add(11, PRPhase, 10, "", "tests bbbbbbbbbbbb 0 default").
		add(920, events.CIPassed, 10, "", "test").
		add(930, events.PRMerged, 10, "", "agent x").
		add(5, events.PROpened, 20, "", "person octo"). // a person's: left out
		add(6, events.CIFailed, 20, "", "test").
		add(7, TestsCancelled, 20, "", "test 99").
		add(8, events.PROpened, 30, "", "agent y"). // still open: no flags yet
		add(9, PRPhase, 30, "", "changes_asked cccccccccccc 0 default").
		add(12, TestsCancelled, 30, "", "test nope")
	now := at(1000) // 01:40 on 2 November
	parts := Timeline(f.evs, now)
	rows := Pulls(f.evs, parts, now)
	days := AddCounts(Daily(parts), rows, f.evs, now)
	if len(days) != 2 {
		t.Fatalf("days: %+v", days)
	}
	d1, d2 := days[0], days[1]
	if d1.PRsReviewed != 0 || d1.PRsChangesAsked != 0 || d1.ChangesAsked != 0 || d1.CommitsWithResults != 0 || d1.CommitsFailed != 0 {
		t.Errorf("flags on day 1 (nothing ended): %+v", d1)
	}
	if d2.PRsReviewed != 1 || d2.PRsChangesAsked != 1 || d2.ChangesAsked != 1 || d2.CommitsWithResults != 2 || d2.CommitsFailed != 1 {
		t.Errorf("flags on day 2 (#10 merged): %+v", d2)
	}
	if d1.TestsRuns != 3 || d1.TestsStopped != 2 || d1.TestsStoppedMinutes != 12.5 {
		t.Errorf("test runs on day 1: runs %d stopped %d minutes %v, want 3, 2, 12.5", d1.TestsRuns, d1.TestsStopped, d1.TestsStoppedMinutes)
	}
	if d2.TestsRuns != 1 || d2.TestsStopped != 0 {
		t.Errorf("test runs on day 2: %d %d", d2.TestsRuns, d2.TestsStopped)
	}
	// A day with counts but no parts is added, in order.
	extra := AddCounts(nil, []Pull{{Repo: "acme/api", PR: 1, Outcome: OutcomeClosed, Ended: at(30), ChangesAsked: 2}}, nil, now)
	if len(extra) != 1 || extra[0].Repo != "acme/api" || extra[0].Date != date(1) || extra[0].ChangesAsked != 2 || extra[0].PRsChangesAsked != 1 {
		t.Fatalf("a day from counts alone: %+v", extra)
	}
}

func TestStoppedMinutes(t *testing.T) {
	for detail, want := range map[string]float64{
		"test 12.5": 12.5, "unit tests 3": 3, "test": 0, "": 0, "test -4": 0, "test NaN": 0, "test Inf": 0, "test 1e12": 0,
	} {
		if got := stoppedMinutes(detail); got != want {
			t.Errorf("%q: %v, want %v", detail, got, want)
		}
	}
}

func TestTimeThrown(t *testing.T) {
	rows := []Pull{
		{Outcome: OutcomeClosed, Seconds: map[string]float64{PartWorking: 600, PartTests: 60}},
		{Outcome: OutcomeMerged, Seconds: map[string]float64{PartTests: 1000}},
		{Outcome: OutcomeOpen, Reopened: true, Seconds: map[string]float64{PartTests: 1000}},
		{Outcome: OutcomeClosed, Reopened: true, Seconds: map[string]float64{PartHeld: 40}},
	}
	if got := TimeThrown(rows); got != 700 {
		t.Fatalf("time thrown %v, want 700", got)
	}
}

// Events saved at the same time (equal At, as two rows added back to back
// can be at the database's microseconds) are read in the order they were
// saved, by ID, whatever order they come in.
func TestSortedUpToSameTimeOrderedByID(t *testing.T) {
	f := new(fixture).
		add(0, events.PROpened, 5, "", "agent claude/x").
		add(10, PRPhase, 5, "", "review_agent aaaaaaaaaaaa 0 default").
		add(10, PRPhase, 5, "", "ready aaaaaaaaaaaa 0 default").
		add(10, PRPhase, 5, "", "held aaaaaaaaaaaa 3 other").
		add(20, events.PRMerged, 5, "", "agent claude/x")
	in := []Event{f.evs[4], f.evs[3], f.evs[1], f.evs[2], f.evs[0]}
	got := sortedUpTo(in, at(15))
	var ids []int64
	for _, e := range got {
		ids = append(ids, e.ID)
	}
	if fmt.Sprint(ids) != "[1 2 3 4]" {
		t.Errorf("IDs in order %v, want [1 2 3 4] (the merge at 20 is after now)", ids)
	}
}

// #2756: pull requests approved through Mergepace (approve_pr) or by a
// review count as reviewed, so the share asking for changes matches the
// verdicts: 1 of 5 here, and the changes-asked suggestion stays hidden.
func TestReviewedCountsEveryVerdict(t *testing.T) {
	t.Parallel()
	f := new(fixture)
	for i, verdict := range []string{"approve_pr", "approve_pr", "approved", "approved", "changes_asked"} {
		pr := 10 + i
		f.add(i, events.PROpened, pr, "", "agent x")
		switch verdict {
		case "approve_pr":
			f.add(i+1, events.Approved, pr, "", "aaaaaaaaaaaa")
		default:
			f.add(i+1, Review, pr, "", verdict+" aaaaaaaaaaaa")
		}
		f.add(i+2, events.PRMerged, pr, "", "agent x")
	}
	now := at(100)
	parts := Timeline(f.evs, now)
	days := AddCounts(Daily(parts), Pulls(f.evs, parts, now), f.evs, now)
	reviewed, asked := 0, 0
	for _, d := range days {
		reviewed += d.PRsReviewed
		asked += d.PRsChangesAsked
	}
	if reviewed != 5 || asked != 1 {
		t.Fatalf("reviewed %d, changes asked %d, want 5 and 1", reviewed, asked)
	}
	for _, s := range Suggest(SuggestInput{PullsReviewed: reviewed, PullsChangesAsked: asked}) {
		if s.ID == SuggestChangesAsked {
			t.Fatalf("changes-asked suggestion shown for 1 of 5: %s", s.Sentence)
		}
	}
}

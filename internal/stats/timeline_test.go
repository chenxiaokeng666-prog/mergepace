package stats

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

var t0 = time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)

// at is t0 plus m minutes.
func at(m int) time.Time { return t0.Add(time.Duration(m) * time.Minute) }

// fixture builds events with IDs in the order they are written.
type fixture struct {
	evs []Event
}

func (f *fixture) add(m int, kind string, pr int, task, detail string) *fixture {
	f.evs = append(f.evs, Event{ID: int64(len(f.evs) + 1), Event: events.Event{
		At: at(m), Repo: "acme/app", Kind: kind, PR: pr, Task: task, Detail: detail,
	}})
	return f
}

// describe writes parts as "name start-end …" in minutes from t0.
func describe(p PullParts) string {
	var b strings.Builder
	for i, part := range p.Parts {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%s %d-%d", part.Name, int(part.Start.Sub(t0)/time.Minute), int(part.End.Sub(t0)/time.Minute))
	}
	return b.String()
}

// checkShape checks that each pull request's parts have a length, never
// overlap and leave no gap except while the pull request was closed, and
// that an open one runs up to now.
func checkShape(t *testing.T, evs []Event, now time.Time, got []PullParts) {
	t.Helper()
	closedAt := map[time.Time]map[int]bool{}
	reopenedAt := map[time.Time]map[int]bool{}
	for _, e := range evs {
		m := map[string]map[time.Time]map[int]bool{events.PRClosed: closedAt, events.PRReopened: reopenedAt}[e.Kind]
		if m == nil {
			continue
		}
		if m[e.At] == nil {
			m[e.At] = map[int]bool{}
		}
		m[e.At][e.PR] = true
	}
	for _, p := range got {
		for i, part := range p.Parts {
			if !part.Start.Before(part.End) {
				t.Errorf("PR %d: part %d (%s) has no length: %v to %v", p.PR, i, part.Name, part.Start, part.End)
			}
			if i == 0 {
				continue
			}
			prev := p.Parts[i-1]
			if prev.End.Equal(part.Start) {
				continue
			}
			if prev.End.After(part.Start) {
				t.Errorf("PR %d: parts %d and %d overlap", p.PR, i-1, i)
			} else if !closedAt[prev.End][p.PR] || !reopenedAt[part.Start][p.PR] {
				t.Errorf("PR %d: gap between parts %d and %d that isn't closed time", p.PR, i-1, i)
			}
		}
		if n := len(p.Parts); p.Outcome == OutcomeOpen && n > 0 && !p.Parts[n-1].End.Equal(now) {
			t.Errorf("PR %d is open but its last part ends at %v, not now", p.PR, p.Parts[n-1].End)
		}
	}
}

type want struct {
	pr       int
	outcome  string
	reopened bool
	parts    string
}

func run(t *testing.T, f *fixture, now int, wants ...want) []PullParts {
	t.Helper()
	got := Timeline(f.evs, at(now))
	checkShape(t, f.evs, at(now), got)
	if len(got) != len(wants) {
		t.Fatalf("got %d pull requests, want %d: %+v", len(got), len(wants), got)
	}
	for i, w := range wants {
		g := got[i]
		if g.PR != w.pr || g.Outcome != w.outcome || g.Reopened != w.reopened {
			t.Errorf("pull request %d: got PR %d %s reopened=%v, want PR %d %s reopened=%v", i, g.PR, g.Outcome, g.Reopened, w.pr, w.outcome, w.reopened)
		}
		if d := describe(g); d != w.parts {
			t.Errorf("PR %d parts:\n got  %s\n want %s", g.PR, d, w.parts)
		}
	}
	return got
}

func TestTimelineEveryPhase(t *testing.T) {
	f := new(fixture).
		add(0, TaskSeen, 0, "#1", "").
		add(2, TaskHeld, 0, "#1", "files #9").
		add(4, events.PRMerged, 9, "#8", "agent claude/8-other").
		add(6, events.ClaimGranted, 0, "#1", "").
		add(20, events.PROpened, 10, "#1", "agent claude/1-thing").
		add(21, PRPhase, 10, "", "draft abcdef123456 0 default").
		add(23, PRPhase, 10, "", "tests abcdef123456 0 default").
		add(24, events.CIFailed, 10, "", "test").
		add(25, PRPhase, 10, "", "tests_failed abcdef123456 0 default").
		add(30, PRPushed, 10, "", "bcdef1234567").
		add(35, PRPhase, 10, "", "changes_asked bcdef1234567 0 default").
		add(40, PRPushed, 10, "", "cdef12345678").
		add(45, PRPhase, 10, "", "review_agent cdef12345678 0 default").
		add(50, PRPhase, 10, "", "review_people cdef12345678 2 risky").
		add(55, PRPhase, 10, "", "held cdef12345678 3 other").
		add(60, PRPhase, 10, "", "ready cdef12345678 0 default").
		add(62, events.PRMerged, 10, "#1", "agent claude/1-thing").
		add(62, events.ClaimDone, 0, "#1", "")
	got := run(t, f, 90, want{10, OutcomeMerged, false,
		"agent 0-2 free_task 2-4 agent 4-6 working 6-20 tests 20-21 working 21-23 tests 23-25 fix_tests 25-30 " +
			"tests 30-35 fix_review 35-40 tests 40-45 review_agent 45-50 review_people 50-55 held 55-60 merge 60-62"})
	if got[0].Task != "#1" || got[0].Repo != "acme/app" {
		t.Errorf("task %q repo %q, want #1 acme/app", got[0].Task, got[0].Repo)
	}
	if d := got[0].Parts[0].Duration(); d != 2*time.Minute {
		t.Errorf("first part lasted %v, want 2m", d)
	}
}

func TestTimelineSameTimeOrderedByID(t *testing.T) {
	// The same events at the same time: the one saved last (higher ID)
	// wins, whatever order they're passed in.
	build := func(readyFirst bool) []Event {
		f := new(fixture).
			add(0, events.PROpened, 5, "", "agent claude/x").
			add(10, PRPhase, 5, "", "ready aaaaaaaaaaaa 0 default").
			add(10, PRPhase, 5, "", "review_agent aaaaaaaaaaaa 0 default")
		if !readyFirst {
			f.evs[1].ID, f.evs[2].ID = f.evs[2].ID, f.evs[1].ID
		}
		// Reverse, so only the sort puts them in order.
		for i, j := 0, len(f.evs)-1; i < j; i, j = i+1, j-1 {
			f.evs[i], f.evs[j] = f.evs[j], f.evs[i]
		}
		return f.evs
	}
	run(t, &fixture{build(true)}, 30, want{5, OutcomeOpen, false, "tests 0-10 review_agent 10-30"})
	run(t, &fixture{build(false)}, 30, want{5, OutcomeOpen, false, "tests 0-10 merge 10-30"})
}

func TestTimelineClampsToOpened(t *testing.T) {
	// The claim was saved after the pull request opened (clocks differ):
	// the time before the pull request ends at pr_opened, and the late
	// claim adds nothing.
	f := new(fixture).
		add(0, TaskSeen, 0, "#2", "").
		add(10, events.PROpened, 7, "#2", "agent claude/2-x").
		add(12, events.ClaimGranted, 0, "#2", "").
		add(15, PRPhase, 7, "", "review_agent aaaaaaaaaaaa 0 default")
	run(t, f, 20, want{7, OutcomeOpen, false, "agent 0-10 tests 10-15 review_agent 15-20"})
}

func TestTimelineClosedAndReopened(t *testing.T) {
	base := func() *fixture {
		return new(fixture).
			add(0, events.PROpened, 3, "", "agent claude/x").
			add(5, PRPhase, 3, "", "review_agent aaaaaaaaaaaa 0 default").
			add(10, events.PRClosed, 3, "", "agent claude/x").
			add(12, PRPhase, 3, "", "held aaaaaaaaaaaa 0 default"). // while closed: ignored
			add(20, events.PRReopened, 3, "", "agent claude/x").
			add(25, PRPhase, 3, "", "review_agent aaaaaaaaaaaa 0 default")
	}
	t.Run("closed last", func(t *testing.T) {
		f := base().add(30, events.PRClosed, 3, "", "agent claude/x")
		run(t, f, 60, want{3, OutcomeClosed, true, "tests 0-5 review_agent 5-10 tests 20-25 review_agent 25-30"})
	})
	t.Run("merged last", func(t *testing.T) {
		f := base().add(30, events.PRClosed, 3, "", "agent claude/x").
			add(40, events.PRReopened, 3, "", "agent claude/x").
			add(42, PRPhase, 3, "", "ready aaaaaaaaaaaa 0 default").
			add(45, events.PRMerged, 3, "", "agent claude/x")
		run(t, f, 60, want{3, OutcomeMerged, true,
			"tests 0-5 review_agent 5-10 tests 20-25 review_agent 25-30 tests 40-42 merge 42-45"})
	})
	t.Run("open last", func(t *testing.T) {
		run(t, base(), 60, want{3, OutcomeOpen, true, "tests 0-5 review_agent 5-10 tests 20-25 review_agent 25-60"})
	})
}

func TestTimelineRedoneTask(t *testing.T) {
	first := func() *fixture {
		return new(fixture).
			add(0, TaskSeen, 0, "#3", "").
			add(5, events.ClaimGranted, 0, "#3", "").
			add(10, events.PROpened, 20, "#3", "agent claude/3-x").
			add(15, PRPhase, 20, "", "review_agent aaaaaaaaaaaa 0 default")
	}
	t.Run("claim still held", func(t *testing.T) {
		f := first().
			add(20, events.PRClosed, 20, "#3", "agent claude/3-x").
			add(30, events.PROpened, 21, "#3", "agent claude/3-y").
			add(35, PRPhase, 21, "", "ready bbbbbbbbbbbb 0 default").
			add(40, events.PRMerged, 21, "#3", "agent claude/3-y").
			add(40, events.ClaimDone, 0, "#3", "")
		run(t, f, 60,
			want{20, OutcomeClosed, false, "agent 0-5 working 5-10 tests 10-15 review_agent 15-20"},
			want{21, OutcomeMerged, false, "working 20-30 tests 30-35 merge 35-40"})
	})
	t.Run("claim given back", func(t *testing.T) {
		f := first().
			add(18, events.ClaimReleased, 0, "#3", "").
			add(20, events.PRClosed, 20, "#3", "agent claude/3-x").
			add(22, TaskSeen, 0, "#3", ""). // listed again: the start stays at the close
			add(25, events.ClaimGranted, 0, "#3", "").
			add(30, events.PROpened, 21, "#3", "agent claude/3-y")
		run(t, f, 40,
			want{20, OutcomeClosed, false, "agent 0-5 working 5-10 tests 10-15 review_agent 15-20"},
			want{21, OutcomeOpen, false, "agent 20-25 working 25-30 unknown 30-40"})
	})
}

func TestTimelineRepeatedPhase(t *testing.T) {
	t.Run("no push between", func(t *testing.T) {
		f := new(fixture).
			add(0, events.PROpened, 4, "", "agent claude/x").
			add(5, PRPhase, 4, "", "review_agent aaaaaaaaaaaa 0 default").
			add(8, PRPhase, 4, "", "review_agent aaaaaaaaaaaa 0 default").
			add(12, PRPhase, 4, "", "review_agent aaaaaaaaaaaa 0 default")
		run(t, f, 20, want{4, OutcomeOpen, false, "tests 0-5 review_agent 5-20"})
	})
	t.Run("push between", func(t *testing.T) {
		f := new(fixture).
			add(0, events.PROpened, 4, "", "agent claude/x").
			add(5, PRPhase, 4, "", "review_agent aaaaaaaaaaaa 0 default").
			add(8, PRPushed, 4, "", "bbbbbbbbbbbb").
			add(12, PRPhase, 4, "", "review_agent bbbbbbbbbbbb 0 default")
		run(t, f, 20, want{4, OutcomeOpen, false, "tests 0-5 review_agent 5-8 tests 8-12 review_agent 12-20"})
	})
	t.Run("draft, push, draft", func(t *testing.T) {
		f := new(fixture).
			add(0, events.PROpened, 4, "", "agent claude/x").
			add(2, PRPhase, 4, "", "draft aaaaaaaaaaaa 0 default").
			add(4, PRPushed, 4, "", "bbbbbbbbbbbb").
			add(6, PRPhase, 4, "", "draft bbbbbbbbbbbb 0 default")
		run(t, f, 20, want{4, OutcomeOpen, false, "tests 0-2 working 2-4 tests 4-6 working 6-20"})
	})
}

func TestTimelineLeavesOutPeople(t *testing.T) {
	f := new(fixture).
		add(0, events.PROpened, 1, "", "person fix/typo").
		add(1, events.PROpened, 2, "", "agent claude/x").
		add(3, PRPhase, 1, "", "ready aaaaaaaaaaaa 0 default").
		add(3, PRPhase, 2, "", "ready aaaaaaaaaaaa 0 default").
		add(5, events.PRMerged, 1, "", "person fix/typo")
	run(t, f, 10, want{2, OutcomeOpen, false, "tests 1-3 merge 3-10"})
}

// A Detail of exactly "person" (no branch after it) isn't the "person
// <branch>" mark (PersonPR), so the pull request counts as an agent's, as
// the merge brake counts it (fail closed).
func TestTimelineBarePersonCountsAsAgent(t *testing.T) {
	f := new(fixture).
		add(0, events.PROpened, 1, "", "person").
		add(3, PRPhase, 1, "", "ready aaaaaaaaaaaa 0 default")
	run(t, f, 10, want{1, OutcomeOpen, false, "tests 0-3 merge 3-10"})
}

func TestTimelineUnknownWithoutPhase(t *testing.T) {
	f := new(fixture).
		add(0, TaskSeen, 0, "#5", "").
		add(2, events.ClaimGranted, 0, "#5", "").
		add(4, events.PROpened, 6, "#5", "agent claude/5-x").
		add(6, PRPushed, 6, "", "bbbbbbbbbbbb").
		add(10, events.PRClosed, 6, "#5", "agent claude/5-x").
		add(15, events.PRReopened, 6, "#5", "agent claude/5-x")
	run(t, f, 20, want{6, OutcomeOpen, true, "agent 0-2 working 2-4 unknown 4-10 unknown 15-20"})
}

func TestTimelineBlockersAndClaimsBeforePull(t *testing.T) {
	f := new(fixture).
		add(0, TaskSeen, 0, "#7", "").
		add(2, TaskHeld, 0, "#7", "after #6").
		add(3, TaskHeld, 0, "#7", "files #50").
		add(5, events.ClaimDone, 0, "#6", "").    // one blocker done…
		add(8, events.PRClosed, 50, "", "agent"). // …and the other: free again
		add(10, events.ClaimGranted, 0, "#7", "").
		add(12, events.ClaimExpired, 0, "#7", "").
		add(14, events.ClaimGranted, 0, "#7", "").
		add(20, events.PROpened, 51, "#7", "agent claude/7-x")
	run(t, f, 25, want{51, OutcomeOpen, false, "agent 0-2 free_task 2-8 agent 8-10 working 10-12 agent 12-14 working 14-20 unknown 20-25"})
}

// A hold under routing.one_at_a_time names the file; the event's pull
// request is the blocker, so it is a free_task wait until that closes.
func TestTimelineOneAtATimeWait(t *testing.T) {
	f := new(fixture).
		add(0, TaskSeen, 0, "#7", "").
		add(2, TaskHeld, 50, "#7", "one_at_a_time docs/one_at_a_time.md").
		add(8, events.PRClosed, 50, "", "agent").
		add(10, events.ClaimGranted, 0, "#7", "").
		add(20, events.PROpened, 51, "#7", "agent claude/7-x")
	run(t, f, 25, want{51, OutcomeOpen, false, "agent 0-2 free_task 2-8 agent 8-10 working 10-20 unknown 20-25"})
}

func TestTimelineEdges(t *testing.T) {
	t.Run("no task starts at opened", func(t *testing.T) {
		f := new(fixture).add(0, events.PROpened, 1, "", "agent claude/x")
		run(t, f, 5, want{1, OutcomeOpen, false, "unknown 0-5"})
	})
	t.Run("task chosen without being listed starts working", func(t *testing.T) {
		f := new(fixture).
			add(0, events.ClaimGranted, 0, "#9", "").
			add(5, events.PROpened, 1, "#9", "agent claude/9-x")
		run(t, f, 6, want{1, OutcomeOpen, false, "working 0-5 unknown 5-6"})
	})
	t.Run("events after now are ignored", func(t *testing.T) {
		f := new(fixture).
			add(0, events.PROpened, 1, "", "agent claude/x").
			add(2, PRPhase, 1, "", "ready aaaaaaaaaaaa 0 default").
			add(9, events.PRMerged, 1, "", "agent claude/x").
			add(9, events.PROpened, 2, "", "agent claude/y")
		run(t, f, 5, want{1, OutcomeOpen, false, "tests 0-2 merge 2-5"})
	})
	t.Run("blocker never done stays free_task", func(t *testing.T) {
		f := new(fixture).
			add(0, TaskSeen, 0, "#7", "").
			add(2, TaskHeld, 0, "#7", "files #50").
			add(10, events.PROpened, 51, "#7", "agent claude/7-x")
		run(t, f, 12, want{51, OutcomeOpen, false, "agent 0-2 free_task 2-10 unknown 10-12"})
	})
	t.Run("pull requests without pr_opened are left out", func(t *testing.T) {
		f := new(fixture).add(0, PRPhase, 1, "", "ready aaaaaaaaaaaa 0 default")
		run(t, f, 5)
	})
}

// Each part a pr_phase starts keeps the kind of line that decided it; a
// repeated phase keeps the part and its line; parts no pr_phase started
// have none.
func TestTimelineKeepsLineKind(t *testing.T) {
	f := new(fixture).
		add(0, events.PROpened, 10, "", "agent x").
		add(5, PRPhase, 10, "", "review_people abcdef123456 2 risky").
		add(8, PRPhase, 10, "", "review_people abcdef123456 0 default").
		add(10, PRPushed, 10, "", "bcdef1234567").
		add(15, PRPhase, 10, "", "review_people bcdef1234567 0 default").
		add(20, PRPhase, 10, "", "ready bcdef1234567").
		add(25, events.PRMerged, 10, "", "agent x")
	got := run(t, f, 30, want{10, OutcomeMerged, false, "tests 0-5 review_people 5-10 tests 10-15 review_people 15-20 merge 20-25"})
	var lines []string
	for _, p := range got[0].Parts {
		lines = append(lines, p.Line)
	}
	if w := []string{"", "risky", "", "default", ""}; strings.Join(lines, ",") != strings.Join(w, ",") {
		t.Fatalf("lines %q, want %q", lines, w)
	}
}

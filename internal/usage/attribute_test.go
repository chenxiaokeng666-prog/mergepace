package usage_test

import (
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/usage"
)

const repo = "acme/app"

var t0 = time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)

func at(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }

func n(v int64) *int64 { return &v }

func ev(min int, kind, agent, task string, pr int, detail string) events.Event {
	return events.Event{At: at(min), Repo: repo, Kind: kind, Agent: agent, Task: task, PR: pr, Detail: detail}
}

func start(id, role string, fire string) usage.Start {
	return usage.Start{ID: id, Repo: repo, Role: role, Started: t0, Fire: fire}
}

func report(id, startID, kind string, min int, read int64) usage.StoredReport {
	return usage.StoredReport{
		Report:     usage.Report{Repo: repo, ReportID: id, StartID: startID, Kind: kind, Tokens: usage.Tokens{Read: n(read)}, Source: "hook"},
		ReceivedAt: at(min),
	}
}

func withEnd(r usage.StoredReport, end string, steps int64) usage.StoredReport {
	r.End, r.Steps = end, n(steps)
	return r
}

// got is the part of a Run the cases check.
type got struct {
	Status        string
	Read          int64 // -1: not known
	Reports       int
	End           string
	Inferred      bool
	Silent        bool
	Setup         time.Duration
	Working       time.Duration
	Tests         time.Duration
	Tasks         []string
	PRs           []int
	Steps         int64
	Role          string
	DidSomething  bool
	Agent, IDPart string
}

func gotOf(r usage.Run) got {
	g := got{Status: r.Status, Read: -1, Reports: r.Reports, End: r.End, Inferred: r.EndInferred, Silent: r.Silent,
		Setup: r.Setup, Working: r.Working, Tests: r.Tests, Tasks: r.Tasks, PRs: r.PRs, Role: r.Role, DidSomething: r.DidSomething, Agent: r.Agent}
	if _, ok := r.Usage(usage.DefaultWeights()); ok && r.Tokens.Read != nil {
		g.Read = *r.Tokens.Read
	}
	if r.Steps != nil {
		g.Steps = *r.Steps
	}
	if !r.Start {
		g.IDPart = r.ID
	}
	return g
}

func TestAttribute(t *testing.T) {
	t.Parallel()
	const b = "octo/builder-a-s-aaaa01"
	const rv = "octo/reviewer-s-bbbb02"
	later := at(5 * 60) // every run is over
	cases := []struct {
		name    string
		starts  []usage.Start
		evs     []events.Event
		reports []usage.StoredReport
		now     time.Time
		want    got
	}{
		{
			name:   "reported: the final's usage and end; setup, working and tests from events",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs: []events.Event{
				ev(2, events.TaskAsked, b, "#1", 0, "assigned"),
				ev(5, events.ClaimGranted, b, "#1", 0, ""),
				ev(45, events.PROpened, "octo", "#1", 10, "agent claude/1-x"),
				ev(45, events.PRPhase, "", "", 10, "tests abcdef123456 1 tests"),
				ev(55, events.PRPhase, "", "", 10, "ready abcdef123456 0 default"),
				ev(60, events.ClaimReleased, b, "#1", 0, ""),
			},
			reports: []usage.StoredReport{
				report("r1", "s-aaaa01", "snapshot", 30, 100),
				withEnd(report("r2", "s-aaaa01", "final", 61, 300), "done", 5),
			},
			now: later,
			want: got{Status: usage.StatusReported, Read: 300, Reports: 2, End: "done", Steps: 5, Setup: 2 * time.Minute,
				Working: 40 * time.Minute, Tests: 10 * time.Minute, Tasks: []string{"#1"}, PRs: []int{10}, Role: "builder", DidSomething: true, Agent: "octo/builder-a"},
		},
		{
			name:   "partial: the largest snapshot; a repeated and a lost snapshot change nothing",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.ClaimGranted, b, "#2", 0, ""), ev(20, events.ClaimReleased, b, "#2", 0, "")},
			reports: []usage.StoredReport{
				report("r1", "s-aaaa01", "snapshot", 5, 100),
				// r2 was lost; r3 repeats under the same report_id.
				report("r3", "s-aaaa01", "snapshot", 15, 400),
				report("R3", "s-aaaa01", "snapshot", 16, 999),
			},
			now:  later,
			want: got{Status: usage.StatusPartial, Read: 400, Reports: 2, End: "done", Inferred: true, Setup: time.Minute, Working: 19 * time.Minute, Tasks: []string{"#2"}, Role: "builder", DidSomething: true, Agent: "octo/builder-a"},
		},
		{
			name:   "not known: no report",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.TaskAsked, b, "", 0, "no_free_task")},
			now:    later,
			want:   got{Status: usage.StatusNotKnown, Read: -1, End: "no_work", Inferred: true, Setup: time.Minute, Role: "builder", Agent: "octo/builder-a"},
		},
		{
			name:   "an ignored report is left out; a report for another start or repository too",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.TaskAsked, b, "", 0, "no_free_task")},
			reports: []usage.StoredReport{
				func() usage.StoredReport {
					r := withEnd(report("r1", "s-aaaa01", "final", 10, 500), "done", 3)
					r.Ignored = true
					return r
				}(),
				report("r2", "s-cccc03", "final", 10, 700),
				func() usage.StoredReport {
					r := report("r3", "s-aaaa01", "final", 10, 800)
					r.Repo = "acme/other"
					return r
				}(),
				report("r4", "", "final", 10, 900),
				report("r5", "s-aaaa01", "snapshot", 30, 50),
			},
			now:  later,
			want: got{Status: usage.StatusPartial, Read: 50, Reports: 1, End: "no_work", Inferred: true, Setup: time.Minute, Role: "builder", Agent: "octo/builder-a"},
		},
		{
			name:   "a report received after now doesn't count yet",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.TaskAsked, b, "", 0, "no_free_task")},
			reports: []usage.StoredReport{
				report("r1", "s-aaaa01", "final", 10, 500),
			},
			now:  at(5),
			want: got{Status: usage.StatusNotKnown, Read: -1, Setup: time.Minute, Role: "builder", Agent: "octo/builder-a"},
		},
		{
			name:   "end inferred: run_limit from the last answer",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.ClaimGranted, b, "#3", 0, ""), ev(30, events.ClaimReleased, b, "#3", 0, ""), ev(31, events.TaskAsked, b, "", 0, "run_limit")},
			now:    later,
			want:   got{Status: usage.StatusNotKnown, Read: -1, End: "run_limit", Inferred: true, Setup: time.Minute, Working: 29 * time.Minute, Tasks: []string{"#3"}, Role: "builder", DidSomething: true, Agent: "octo/builder-a"},
		},
		{
			name:   "end inferred: budget from a usage budget answer",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.TaskAsked, b, "", 0, "usage_budget")},
			now:    later,
			want:   got{Status: usage.StatusNotKnown, Read: -1, End: "budget", Inferred: true, Setup: time.Minute, Role: "builder", Agent: "octo/builder-a"},
		},
		{
			name:   "end inferred: error from a refused fire",
			starts: []usage.Start{start("s-aaaa01", "builder", "failed")},
			now:    at(1),
			want:   got{Status: usage.StatusNotKnown, Read: -1, End: "error", Inferred: true, Role: "builder"},
		},
		{
			name:   "end inferred: error from a 429",
			starts: []usage.Start{start("s-aaaa01", "builder", "limited")},
			now:    later,
			want:   got{Status: usage.StatusNotKnown, Read: -1, End: "error", Inferred: true, Silent: true, Role: "builder"},
		},
		{
			name:   "end inferred: error when its only claim ran out",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.ClaimGranted, b, "#4", 0, ""), ev(121, events.ClaimExpired, "", "#4", 0, "")},
			now:    later,
			want:   got{Status: usage.StatusNotKnown, Read: -1, End: "error", Inferred: true, Setup: time.Minute, Working: 2 * time.Hour, Tasks: []string{"#4"}, Role: "builder", DidSomething: true, Agent: "octo/builder-a"},
		},
		{
			name:   "end inferred: done when its claim ended done",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.ClaimGranted, b, "#5", 0, ""), ev(50, events.ClaimDone, "", "#5", 0, "")},
			now:    later,
			want:   got{Status: usage.StatusNotKnown, Read: -1, End: "done", Inferred: true, Setup: time.Minute, Working: 49 * time.Minute, Tasks: []string{"#5"}, Role: "builder", DidSomething: true, Agent: "octo/builder-a"},
		},
		{
			name:   "end inferred: a reviewer that approved is done",
			starts: []usage.Start{{ID: "s-bbbb02", Repo: repo, Role: "reviewer", PR: 7, Started: t0, Fire: "sent"}},
			evs: []events.Event{
				ev(0, events.PRPhase, "", "", 7, "tests abcdef123456 1 tests"),
				ev(3, events.CanMerge, rv, "", 7, "not_yet"),
				ev(12, events.PRPhase, "", "", 7, "review_agent abcdef123456 2 other"),
				ev(20, events.Approved, rv, "", 7, "abcdef123456"),
			},
			now:  later,
			want: got{Status: usage.StatusNotKnown, Read: -1, End: "done", Inferred: true, Setup: 3 * time.Minute, Tests: 12 * time.Minute, PRs: []int{7}, Role: "reviewer", DidSomething: true, Agent: "octo/reviewer"},
		},
		{
			name:   "a run that never called in: silent, not known, no end",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			now:    later,
			want:   got{Status: usage.StatusNotKnown, Read: -1, Silent: true, Role: "builder"},
		},
		{
			name:   "still running: no end yet",
			starts: []usage.Start{start("s-aaaa01", "builder", "sent")},
			evs:    []events.Event{ev(1, events.TaskAsked, b, "", 0, "no_free_task")},
			reports: []usage.StoredReport{
				report("r1", "s-aaaa01", "snapshot", 20, 70),
			},
			now:  at(30),
			want: got{Status: usage.StatusPartial, Read: 70, Reports: 1, Setup: time.Minute, Role: "builder", Agent: "octo/builder-a"},
		},
		{
			name: "a visit: not known, reports without a start ID count for no run",
			evs:  []events.Event{ev(1, events.TaskAsked, "Octo/Poller", "", 0, "no_free_task")},
			reports: []usage.StoredReport{
				func() usage.StoredReport { r := report("r1", "", "final", 2, 500); r.Agent = "octo/poller"; return r }(),
			},
			now:  later,
			want: got{Status: usage.StatusNotKnown, Read: -1, End: "no_work", Inferred: true, Role: "builder", Agent: "octo/poller", IDPart: "octo/poller@2026-11-14T09:01:00Z"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			runs := usage.Attribute(c.starts, c.evs, c.reports, c.now)
			if len(runs) != 1 {
				t.Fatalf("got %d runs, want 1: %+v", len(runs), runs)
			}
			if g := gotOf(runs[0]); !reflect.DeepEqual(g, c.want) {
				t.Errorf("got  %+v\nwant %+v", g, c.want)
			}
		})
	}
}

func TestAttributeNotKnownIsNeverZero(t *testing.T) {
	t.Parallel()
	runs := usage.Attribute([]usage.Start{start("s-aaaa01", "builder", "sent")}, nil, nil, at(300))
	if u, ok := runs[0].Usage(usage.DefaultWeights()); ok || u != 0 {
		t.Errorf("Usage = %v, %v; want not known", u, ok)
	}
	zero := usage.Attribute([]usage.Start{start("s-aaaa01", "builder", "sent")}, nil,
		[]usage.StoredReport{report("r1", "s-aaaa01", "final", 10, 0)}, at(300))
	if u, ok := zero[0].Usage(usage.DefaultWeights()); !ok || u != 0 {
		t.Errorf("a reported 0: Usage = %v, %v; want 0, known", u, ok)
	}
}

// The usage runs are the stats runs: same limits, same runs and visits.
func TestAttributeCountsRunsAsStats(t *testing.T) {
	t.Parallel()
	if usage.RunLimit != stats.RunLimit || usage.VisitGap != stats.VisitGap || usage.CallInWithin != stats.CallInWithin {
		t.Fatal("usage's run limits differ from stats'")
	}
	starts := []usage.Start{
		start("s-aaaa01", "builder", "sent"),
		{ID: "s-bbbb02", Repo: repo, Role: "reviewer", PR: 7, Started: at(10), Fire: "sent"},
		{ID: "s-dddd04", Repo: repo, Started: at(20), Fire: "sent"},
	}
	evs := []events.Event{
		ev(1, events.ClaimGranted, "octo/builder-a-s-aaaa01", "#1", 0, ""),
		ev(200, events.TaskAsked, "octo/builder-a-s-aaaa01", "", 0, "no_free_task"), // after the run limit: a visit
		ev(15, events.Review, "someone", "", 7, "approved abcdef123456"),
		ev(5, events.TaskAsked, "poller", "", 0, "no_free_task"),
		ev(20, events.TaskAsked, "poller", "", 0, "no_free_task"),
		ev(60, events.TaskAsked, "poller", "", 0, "no_free_task"), // a new visit
		ev(30, events.ClaimReleased, "", "#1", 0, "start_silent"),
	}
	var ss []stats.StartInfo
	for _, s := range starts {
		ss = append(ss, stats.StartInfo{ID: s.ID, Repo: s.Repo, Role: s.Role, PR: s.PR, Task: s.Task, Started: s.Started, CalledIn: s.CalledIn})
	}
	var sevs []stats.Event
	for _, e := range evs {
		sevs = append(sevs, stats.Event{Event: e})
	}
	now := at(400)
	want := stats.Runs(ss, sevs, now)
	got := usage.Attribute(starts, evs, nil, now)
	if len(got) != len(want) {
		t.Fatalf("got %d runs, stats has %d", len(got), len(want))
	}
	for i := range want {
		w, g := want[i], got[i]
		if g.ID != w.ID || g.Agent != w.Agent || g.Role != w.Role || g.Start != w.Start || !g.Started.Equal(w.Started) ||
			!g.Ended.Equal(w.Ended) || g.Silent != w.Silent || g.DidSomething != w.DidSomething {
			t.Errorf("run %d: got %+v\nstats %+v", i, g, w)
		}
	}
}

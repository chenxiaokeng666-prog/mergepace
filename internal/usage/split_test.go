package usage_test

import (
	"math"
	"reflect"
	"testing"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/usage"
)

// part is the part of a usage.Part the cases check.
type part struct {
	Role  string
	Task  string
	PR    int
	Usage float64
	Rule  int
}

func partsOf(list []usage.Part) []part {
	out := []part{}
	for _, p := range list {
		out = append(out, part{p.Role, p.Task, p.PR, math.Round(p.Usage*1000) / 1000, p.Rule})
	}
	return out
}

func snap(id, startID string, min int, read int64, task string, pr int) usage.StoredReport {
	r := report(id, startID, "snapshot", min, read)
	r.Task, r.PR = task, pr
	return r
}

func TestSplit(t *testing.T) {
	t.Parallel()
	const b = "octo/builder-a-s-aaaa01"
	const b2 = "octo/builder-b-s-cccc03"
	const rv = "octo/reviewer-s-bbbb02"
	const (
		builder  = usage.RoleBuilder
		reviewer = usage.RoleReviewer
		merger   = usage.RoleMerger
	)
	// threeTasks: a builder holds #1, #2 and #3 for 30 minutes each, opening
	// pull requests 11, 12 and 13.
	threeTasks := []events.Event{
		ev(8, events.TaskAsked, b, "", 0, "assigned"),
		ev(10, events.ClaimGranted, b, "#1", 0, ""),
		ev(38, events.PROpened, "", "#1", 11, ""),
		ev(40, events.ClaimReleased, b, "#1", 0, ""),
		ev(50, events.ClaimGranted, b, "#2", 0, ""),
		ev(78, events.PROpened, "", "#2", 12, ""),
		ev(80, events.ClaimReleased, b, "#2", 0, ""),
		ev(90, events.ClaimGranted, b, "#3", 0, ""),
		ev(118, events.PROpened, "", "#3", 13, ""),
		ev(120, events.ClaimReleased, b, "#3", 0, ""),
	}
	cases := []struct {
		name    string
		starts  []usage.Start
		evs     []events.Event
		reports []usage.StoredReport
		parts   []part
		tasks   []usage.TaskUsage
		pulls   []usage.PullUsage
	}{
		{
			name:   "rule 1: a snapshot names its task, the rest by time held",
			starts: []usage.Start{start("s-aaaa01", builder, "sent")},
			evs: []events.Event{
				ev(10, events.ClaimGranted, b, "#1", 0, ""),
				ev(40, events.ClaimReleased, b, "#1", 0, ""),
				ev(40, events.ClaimGranted, b, "#2", 0, ""),
				ev(50, events.ClaimReleased, b, "#2", 0, ""),
			},
			reports: []usage.StoredReport{
				snap("r1", "s-aaaa01", 20, 500, "#2", 0),
				report("r2", "s-aaaa01", "final", 60, 900),
			},
			parts: []part{
				{builder, "#2", 0, 500, usage.RuleNamed},
				{builder, "#1", 0, 300, usage.RuleOtherwise},
				{builder, "#2", 0, 100, usage.RuleOtherwise},
			},
			tasks: []usage.TaskUsage{
				{Repo: repo, Task: "#1", Builder: usage.Sum{Usage: 300, Runs: 1}},
				{Repo: repo, Task: "#2", Builder: usage.Sum{Usage: 600, Runs: 1}},
			},
		},
		{
			name:   "rule 1: a reviewer's snapshot names its pull request",
			starts: []usage.Start{start("s-bbbb02", reviewer, "sent")},
			evs: []events.Event{
				ev(5, events.CanMerge, rv, "", 11, "not_yet"),
				ev(9, events.CanMerge, rv, "", 12, "not_yet"),
			},
			reports: []usage.StoredReport{
				snap("r1", "s-bbbb02", 8, 300, "", 11),
				report("r2", "s-bbbb02", "final", 20, 500),
			},
			parts: []part{
				{reviewer, "", 11, 300, usage.RuleNamed},
				{reviewer, "", 11, 100, usage.RuleOtherwise},
				{reviewer, "", 12, 100, usage.RuleOtherwise},
			},
			pulls: []usage.PullUsage{
				{Repo: repo, PR: 11, Review: usage.Sum{Usage: 400, Runs: 1}, Rounds: 1},
				{Repo: repo, PR: 12, Review: usage.Sum{Usage: 100, Runs: 1}, Rounds: 1},
			},
		},
		{
			name:   "a 3-task run with snapshots at its boundaries",
			starts: []usage.Start{start("s-aaaa01", builder, "sent")},
			evs:    threeTasks,
			reports: []usage.StoredReport{
				snap("r1", "s-aaaa01", 9, 300, "", 0),   // before next_task: setup
				snap("r2", "s-aaaa01", 39, 1300, "", 0), // before release #1
				snap("r3", "s-aaaa01", 49, 1400, "", 0), // before next_task
				snap("r4", "s-aaaa01", 79, 2400, "", 0),
				snap("r5", "s-aaaa01", 89, 2500, "", 0),
				snap("r6", "s-aaaa01", 119, 3500, "", 0),
				report("r7", "s-aaaa01", "final", 125, 3600),
			},
			parts: []part{
				{builder, "#1", 0, 1100, usage.RuleBetween},
				{builder, "#2", 0, 1100, usage.RuleBetween},
				{builder, "#3", 0, 1100, usage.RuleBetween},
				{builder, "#1", 0, 100, usage.RuleOtherwise},
				{builder, "#2", 0, 100, usage.RuleOtherwise},
				{builder, "#3", 0, 100, usage.RuleOtherwise},
			},
			tasks: []usage.TaskUsage{
				{Repo: repo, Task: "#1", Builder: usage.Sum{Usage: 1200, Runs: 1}},
				{Repo: repo, Task: "#2", Builder: usage.Sum{Usage: 1200, Runs: 1}},
				{Repo: repo, Task: "#3", Builder: usage.Sum{Usage: 1200, Runs: 1}},
			},
			pulls: []usage.PullUsage{
				{Repo: repo, PR: 11, Task: "#1", Builder: usage.Sum{Usage: 1200, Runs: 1}, Rounds: 1},
				{Repo: repo, PR: 12, Task: "#2", Builder: usage.Sum{Usage: 1200, Runs: 1}, Rounds: 1},
				{Repo: repo, PR: 13, Task: "#3", Builder: usage.Sum{Usage: 1200, Runs: 1}, Rounds: 1},
			},
		},
		{
			name:    "the same run without snapshots: by time held",
			starts:  []usage.Start{start("s-aaaa01", builder, "sent")},
			evs:     append(threeTasks[:len(threeTasks):len(threeTasks)], ev(101, events.ClaimReleased, b, "#3", 0, "")),
			reports: []usage.StoredReport{report("r1", "s-aaaa01", "final", 125, 2500)},
			// #3 is given back at 101: held 11 minutes against 30 and 30.
			parts: []part{
				{builder, "#1", 0, 1056.338, usage.RuleOtherwise},
				{builder, "#2", 0, 1056.338, usage.RuleOtherwise},
				{builder, "#3", 0, 387.324, usage.RuleOtherwise},
			},
		},
		{
			name:   "a reviewer of 2 pull requests, with review rounds",
			starts: []usage.Start{start("s-bbbb02", reviewer, "sent")},
			evs: []events.Event{
				ev(1, events.PROpened, "", "#1", 11, ""),
				ev(2, events.Review, "octo", "", 11, "changes_asked aaaaaaaaaaaa"),
				ev(3, events.PRPhase, "", "", 11, "changes_asked aaaaaaaaaaaa 0 default"),
				ev(4, events.PRPhase, "", "", 11, "review_agent bbbbbbbbbbbb 0 default"),
				ev(5, events.CanMerge, rv, "", 11, "not_yet"),
				ev(6, events.Review, "octo", "", 11, "changes_asked bbbbbbbbbbbb"),
				ev(10, events.CanMerge, rv, "", 12, "yes"),
				ev(12, events.Approved, rv, "", 12, "cccccccccccc"),
			},
			reports: []usage.StoredReport{report("r1", "s-bbbb02", "final", 20, 800)},
			parts: []part{
				{reviewer, "", 11, 400, usage.RuleOtherwise},
				{reviewer, "", 12, 400, usage.RuleOtherwise},
			},
			pulls: []usage.PullUsage{
				{Repo: repo, PR: 11, Task: "#1", Review: usage.Sum{Usage: 400, Runs: 1}, Rounds: 3},
				{Repo: repo, PR: 12, Review: usage.Sum{Usage: 400, Runs: 1}, Rounds: 1},
			},
		},
		{
			name:    "a run that did nothing",
			starts:  []usage.Start{start("s-aaaa01", builder, "sent")},
			evs:     []events.Event{ev(3, events.TaskAsked, b, "", 0, "no_free_task")},
			reports: []usage.StoredReport{report("r1", "s-aaaa01", "final", 4, 50)},
			parts:   []part{{builder, "", 0, 50, usage.RuleOtherwise}},
		},
		{
			name:   "a merger run",
			starts: []usage.Start{start("s-aaaa01", builder, "sent")},
			evs: []events.Event{
				ev(3, events.CanMerge, b, "", 11, "yes"),
			},
			reports: []usage.StoredReport{report("r1", "s-aaaa01", "final", 4, 20)},
			parts:   []part{{merger, "", 11, 20, usage.RuleOtherwise}},
			pulls:   []usage.PullUsage{{Repo: repo, PR: 11, Merge: usage.Sum{Usage: 20, Runs: 1}, Rounds: 1}},
		},
		{
			name: "a task with one run not known is not complete",
			starts: []usage.Start{
				start("s-aaaa01", builder, "sent"),
				{ID: "s-cccc03", Repo: repo, Role: builder, Started: at(60), Fire: "sent"},
			},
			evs: []events.Event{
				ev(10, events.ClaimGranted, b, "#1", 0, ""),
				ev(30, events.PROpened, "", "#1", 11, ""),
				ev(31, events.ClaimReleased, b, "#1", 0, ""),
				ev(70, events.ClaimGranted, b2, "#1", 0, ""), // a fix round, not reported
				ev(80, events.CanMerge, b2, "", 11, "not_yet"),
				ev(90, events.ClaimReleased, b2, "#1", 0, ""),
			},
			reports: []usage.StoredReport{report("r1", "s-aaaa01", "final", 35, 700)},
			parts:   []part{{builder, "#1", 0, 700, usage.RuleOtherwise}},
			tasks:   []usage.TaskUsage{{Repo: repo, Task: "#1", Builder: usage.Sum{Usage: 700, Runs: 1, NotKnown: 1}}},
			pulls:   []usage.PullUsage{{Repo: repo, PR: 11, Task: "#1", Builder: usage.Sum{Usage: 700, Runs: 1, NotKnown: 1}, Rounds: 1}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			now := at(5 * 60)
			runs := usage.Attribute(c.starts, c.evs, c.reports, now)
			got := usage.Split(runs, c.evs, c.reports, usage.DefaultWeights(), now)
			if p := partsOf(got.Parts); !reflect.DeepEqual(p, c.parts) {
				t.Errorf("parts:\n got %+v\nwant %+v", p, c.parts)
			}
			if c.tasks != nil && !reflect.DeepEqual(got.Tasks, c.tasks) {
				t.Errorf("tasks:\n got %+v\nwant %+v", got.Tasks, c.tasks)
			}
			if c.pulls != nil && !reflect.DeepEqual(got.Pulls, c.pulls) {
				t.Errorf("pulls:\n got %+v\nwant %+v", got.Pulls, c.pulls)
			}
			for _, tu := range got.Tasks {
				if tu.Builder.NotKnown > 0 == tu.Builder.Complete() {
					t.Errorf("task %s: Complete() = %v with %d not known", tu.Task, tu.Builder.Complete(), tu.Builder.NotKnown)
				}
			}
		})
	}
}

// TestSplitKeepsTheRunsUsage: the parts of a run add up to its usage.
func TestSplitKeepsTheRunsUsage(t *testing.T) {
	t.Parallel()
	const b = "octo/builder-a-s-aaaa01"
	evs := []events.Event{
		ev(10, events.ClaimGranted, b, "#1", 0, ""),
		ev(20, events.ClaimReleased, b, "#1", 0, ""),
		ev(25, events.ClaimGranted, b, "#2", 0, ""),
		ev(45, events.ClaimReleased, b, "#2", 0, ""),
	}
	reports := []usage.StoredReport{
		snap("r1", "s-aaaa01", 5, 100, "", 0),
		snap("r2", "s-aaaa01", 15, 400, "", 0),
		snap("r3", "s-aaaa01", 30, 350, "", 0), // lower than before: adds nothing
		snap("r4", "s-aaaa01", 40, 900, "#2", 0),
		report("r5", "s-aaaa01", "final", 50, 1000),
	}
	now := at(300)
	runs := usage.Attribute([]usage.Start{start("s-aaaa01", usage.RoleBuilder, "sent")}, evs, reports, now)
	want, _ := runs[0].Usage(usage.DefaultWeights())
	var sum float64
	for _, p := range usage.Split(runs, evs, reports, usage.DefaultWeights(), now).Parts {
		sum += p.Usage
	}
	if math.Abs(sum-want) > 1e-9 {
		t.Errorf("parts add up to %v, want the run's %v", sum, want)
	}
}

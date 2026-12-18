package stats

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// describeRun writes a run as "id agent role start=… did=… silent=…
// minutes a-b answers", in minutes from t0.
func describeRun(r Run) string {
	ended := "-"
	if !r.Ended.IsZero() {
		ended = fmt.Sprint(int(r.Ended.Sub(t0) / time.Minute))
	}
	var ans []string
	for _, k := range slices.Sorted(maps.Keys(r.Answers)) {
		ans = append(ans, fmt.Sprintf("%s:%d", k, r.Answers[k]))
	}
	return fmt.Sprintf("%s %q %s start=%v did=%v silent=%v %d-%s [%s]", r.ID, r.Agent, r.Role, r.Start, r.DidSomething, r.Silent,
		int(r.Started.Sub(t0)/time.Minute), ended, strings.Join(ans, " "))
}

func start(id, role string, pr int, m int, calledIn int) StartInfo {
	s := StartInfo{ID: id, Repo: "acme/app", Role: role, PR: pr, Started: at(m)}
	if calledIn >= 0 {
		s.CalledIn = at(calledIn)
	}
	return s
}

func TestRuns(t *testing.T) {
	t.Parallel()
	const b, r = "x/builder-s-7f3c01a9b2", "x/reviewer-s-91d2aa0c3e"
	for _, c := range []struct {
		name   string
		starts []StartInfo
		f      *fixture
		now    int
		want   []string
	}{
		{"a start with a claim did something", []StartInfo{start("s-7f3c01a9b2", RoleBuilder, 0, 0, 2)}, new(fixture).
			withAgent(2, events.TaskAsked, b, 0, "#1", "assigned").
			withAgent(2, events.ClaimGranted, b, 0, "#1", "").
			withAgent(40, events.ClaimReleased, b, 0, "#1", ""), 300,
			[]string{`s-7f3c01a9b2 "x/builder" builder start=true did=true silent=false 0-40 [assigned:1]`}},
		{"a start without a claim did nothing", []StartInfo{start("s-7f3c01a9b2", RoleBuilder, 0, 0, 3)}, new(fixture).
			withAgent(3, events.TaskAsked, b, 0, "", "no_free_task").
			withAgent(20, events.TaskAsked, b, 0, "", "no_free_task"), 300,
			[]string{`s-7f3c01a9b2 "x/builder" builder start=true did=false silent=false 0-20 [no_free_task:2]`}},
		{"a start that never called in is silent", []StartInfo{start("s-7f3c01a9b2", RoleBuilder, 0, 0, -1)}, new(fixture), 300,
			[]string{`s-7f3c01a9b2 "" builder start=true did=false silent=true 0-- []`}},
		{"a start younger than 10 minutes isn't silent yet", []StartInfo{start("s-7f3c01a9b2", RoleBuilder, 0, 0, -1)}, new(fixture), 9,
			[]string{`s-7f3c01a9b2 "" builder start=true did=false silent=false 0-- []`}},
		{"a reviewer start for #5 with a code host review of #5 did something",
			[]StartInfo{start("s-91d2aa0c3e", RoleReviewer, 5, 0, 1)}, new(fixture).
				withAgent(1, events.TaskAsked, r, 0, "", "no_free_task").
				withAgent(30, Review, "octo", 5, "", "approved abc"), 300,
			[]string{`s-91d2aa0c3e "x/reviewer" reviewer start=true did=true silent=false 0-1 [no_free_task:1]`}},
		{"a reviewer start for #5 without a review did nothing",
			[]StartInfo{start("s-91d2aa0c3e", RoleReviewer, 5, 0, 1)}, new(fixture).
				withAgent(1, events.TaskAsked, r, 0, "", "no_free_task").
				withAgent(30, Review, "octo", 6, "", "approved abc").
				withAgent(190, Review, "octo", 5, "", "approved abc"), 300,
			[]string{`s-91d2aa0c3e "x/reviewer" reviewer start=true did=false silent=false 0-1 [no_free_task:1]`}},
		{"a reviewer start that asked can_merge did something",
			[]StartInfo{start("s-91d2aa0c3e", RoleReviewer, 0, 0, 1)}, new(fixture).
				withAgent(4, events.CanMerge, r, 7, "", "not_yet"), 300,
			[]string{`s-91d2aa0c3e "x/reviewer" reviewer start=true did=true silent=false 0-4 []`}},
		{"an event 3 h 1 min after the start isn't counted", []StartInfo{start("s-7f3c01a9b2", RoleBuilder, 0, 0, 1)}, new(fixture).
			withAgent(1, events.TaskAsked, b, 0, "", "no_free_task").
			withAgent(181, events.ClaimGranted, b, 0, "#1", ""), 300,
			[]string{`s-7f3c01a9b2 "x/builder" builder start=true did=false silent=false 0-1 [no_free_task:1]`}},
		{"an event 3 h after the start is counted", []StartInfo{start("s-7f3c01a9b2", RoleBuilder, 0, 0, 1)}, new(fixture).
			withAgent(1, events.TaskAsked, b, 0, "", "no_free_task").
			withAgent(180, events.ClaimGranted, b, 0, "#1", ""), 300,
			[]string{`s-7f3c01a9b2 "x/builder" builder start=true did=true silent=false 0-180 [no_free_task:1]`}},
		{"visits are split by a 30-minute gap", nil, new(fixture).
			withAgent(0, events.TaskAsked, "x/Loop", 0, "", "no_free_task").
			withAgent(30, events.TaskAsked, "x/Loop", 0, "#2", "assigned").
			withAgent(31, events.ClaimGranted, "x/Loop", 0, "#2", ""), 300,
			[]string{
				`x/loop@2026-11-01T09:00:00Z "x/loop" builder start=false did=false silent=false 0-0 [no_free_task:1]`,
				`x/loop@2026-11-01T09:30:00Z "x/loop" builder start=false did=true silent=false 30-31 [assigned:1]`}},
		{"visits aren't split by a 29-minute gap", nil, new(fixture).
			withAgent(0, events.TaskAsked, "x/loop", 0, "", "no_free_task").
			withAgent(29, events.TaskAsked, "x/loop", 0, "", "no_free_task").
			withAgent(58, events.TaskAsked, "x/loop", 0, "", "no_free_task"), 300,
			[]string{`x/loop@2026-11-01T09:00:00Z "x/loop" builder start=false did=false silent=false 0-58 [no_free_task:3]`}},
		{"a visit is a reviewer when the agent approved and never took a task", nil, new(fixture).
			withAgent(0, events.Approved, "x/rev", 4, "", "abc").
			withAgent(60, events.TaskAsked, "x/rev", 0, "", "no_free_task").
			withAgent(100, Review, "octo", 4, "", "approved abc"), 300,
			[]string{
				`x/rev@2026-11-01T09:00:00Z "x/rev" reviewer start=false did=true silent=false 0-0 []`,
				`x/rev@2026-11-01T10:00:00Z "x/rev" reviewer start=false did=false silent=false 60-60 [no_free_task:1]`}},
		{"Mergepace's release of a silent start's claim isn't a call", []StartInfo{start("s-7f3c01a9b2", RoleBuilder, 0, 0, -1)}, new(fixture).
			withAgent(15, events.ClaimReleased, b, 0, "#1", "start_silent").
			withAgent(15, events.ClaimReleased, "x/other", 0, "#2", "start_silent"), 300,
			[]string{`s-7f3c01a9b2 "" builder start=true did=false silent=true 0-- []`}},
		{"a call with an unloaded start ID is neither a run nor a visit", nil, new(fixture).
			withAgent(0, events.ClaimGranted, b, 0, "#1", ""), 300,
			nil},
		{"an unloaded start ID in another repository's start doesn't count", []StartInfo{{ID: "s-7f3c01a9b2", Repo: "other/app", Role: RoleBuilder, Started: at(0)}}, new(fixture).
			withAgent(1, events.ClaimGranted, b, 0, "#1", ""), 300,
			[]string{`s-7f3c01a9b2 "" builder start=true did=false silent=true 0-- []`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			var got []string
			for _, run := range Runs(c.starts, c.f.evs, at(c.now)) {
				got = append(got, describeRun(run))
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestRunCounts(t *testing.T) {
	t.Parallel()
	starts := []StartInfo{
		start("s-aaaa000001", RoleReviewer, 0, 0, 1),
		start("s-aaaa000002", RoleReviewer, 0, 60, 61),
		start("s-bbbb000001", RoleBuilder, 0, 10, -1),
	}
	f := new(fixture).
		withAgent(1, events.Approved, "x/rev-s-aaaa000001", 4, "", "abc").
		withAgent(61, events.TaskAsked, "x/rev-s-aaaa000002", 0, "", "no_free_task").
		withAgent(5, events.ClaimGranted, "x/loop", 0, "#1", "")
	runs := Runs(starts, f.evs, at(300))
	days := AddRuns(nil, runs)
	if len(days) != 1 {
		t.Fatalf("got %d days, want 1", len(days))
	}
	want := RunCounts{Runs: 4, RunsIdle: 1, RunsSilent: 1, ReviewerRuns: 2, ReviewerGapSeconds: 3600}
	if days[0].RunCounts != want {
		t.Errorf("day: got %+v, want %+v", days[0].RunCounts, want)
	}
	var got []string
	for _, a := range RunsByAgent(runs) {
		got = append(got, fmt.Sprintf("%s %+v", a.Agent, a.RunCounts))
	}
	wantAgents := []string{
		"x/loop {Runs:1 RunsIdle:0 RunsSilent:0 ReviewerRuns:0 ReviewerGapSeconds:0}",
		"x/rev {Runs:2 RunsIdle:1 RunsSilent:0 ReviewerRuns:2 ReviewerGapSeconds:3600}",
	}
	if !slices.Equal(got, wantAgents) {
		t.Errorf("agents: got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(wantAgents, "\n"))
	}
}

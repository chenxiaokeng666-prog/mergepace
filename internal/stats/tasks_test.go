package stats

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// minutes is m minutes after t0, or "-" for the zero time.
func minutes(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return fmt.Sprint(int(t.Sub(t0) / time.Minute))
}

func roundOf(r TaskRound) string {
	return fmt.Sprintf("%s r%d pr%d %s seen %s held %s taken %s ended %s agent %.0f free %.0f [%s]",
		r.Task, r.Round, r.PR, r.Outcome, minutes(r.Seen), minutes(r.FirstHeld), minutes(r.Taken), minutes(r.Ended),
		r.Agent, r.FreeTask, strings.Join(r.Blockers, ", "))
}

const noTask = ""

func TestTasks(t *testing.T) {
	for _, c := range []struct {
		name string
		f    *fixture
		now  int
		want []string
	}{
		{"given back", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimReleased, 0, "#1", ""),
			100, []string{"#1 r1 pr0 given_back seen 0 held - taken 10 ended 40 agent 600 free 0 []"}},
		{"ran out of time", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(10, events.ClaimGranted, 0, "#1", "").
			add(130, events.ClaimExpired, 0, "#1", ""),
			200, []string{"#1 r1 pr0 ran_out seen 0 held - taken 10 ended 130 agent 600 free 0 []"}},
		{"a claim still held is open", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(10, events.ClaimGranted, 0, "#1", ""),
			30, []string{"#1 r1 pr0 open seen 0 held - taken 10 ended - agent 600 free 0 []"}},
		{"a takeover is neither taken again nor given back", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(10, events.ClaimGranted, 0, "#1", "").
			add(30, events.ClaimReleased, 0, "#1", "takeover").
			add(30, events.ClaimGranted, 0, "#1", "from builder-1"),
			60, []string{"#1 r1 pr0 open seen 0 held - taken 10 ended - agent 600 free 0 []"}},
		{"a redo is two rounds", new(fixture).
			add(0, events.ClaimGranted, 0, "#1", "").
			add(10, events.PROpened, 10, "#1", "agent x").
			add(15, events.ClaimReleased, 0, "#1", "").
			add(20, events.PRClosed, 10, "#1", "").
			add(30, events.ClaimGranted, 0, "#1", "").
			add(40, events.PROpened, 11, "#1", "agent x").
			add(50, events.PRMerged, 11, "#1", ""),
			60, []string{
				"#1 r1 pr10 pr seen - held - taken 0 ended 20 agent 0 free 0 []",
				"#1 r2 pr11 pr seen - held - taken 30 ended 50 agent 600 free 0 []",
			}},
		{"a person's pull request on a given-back task is left out", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(10, events.ClaimGranted, 0, "#1", "").
			add(20, events.PROpened, 9, "#1", "person octo").
			add(40, events.ClaimReleased, 0, "#1", ""),
			100, []string{"#1 r1 pr0 given_back seen 0 held - taken 10 ended 40 agent 600 free 0 []"}},
		{"seen again after its pull request merged", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(10, events.ClaimGranted, 0, "#1", "").
			add(30, events.PROpened, 8, "#1", "agent x").
			add(35, events.ClaimReleased, 0, "#1", "").
			add(40, events.PRMerged, 8, "#1", "").
			add(50, TaskSeen, 0, "#1", ""),
			60, []string{
				"#1 r1 pr8 pr seen 0 held - taken 10 ended 40 agent 600 free 0 []",
				// Round 2 waits for an agent from the merge, as in Timeline.
				"#1 r2 pr0 open seen 50 held - taken - ended - agent 1200 free 0 []",
			}},
		{"held by files, then free", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(5, TaskHeld, 0, "#1", "files #7").
			add(5, TaskHeld, 0, "#1", "files #7"). // noted again
			add(25, events.PRMerged, 7, noTask, "").
			add(30, events.ClaimGranted, 0, "#1", "").
			add(50, events.PROpened, 8, "#1", "agent x"),
			60, []string{"#1 r1 pr8 pr seen 0 held 5 taken 30 ended - agent 600 free 1200 [files #7]"}},
		{"held by an After: task", new(fixture).
			add(0, TaskSeen, 0, "#1", "").
			add(0, TaskHeld, 0, "#1", "after #44").
			add(25, events.ClaimDone, 0, "#44", "").
			add(30, events.ClaimGranted, 0, "#1", "").
			add(50, events.PROpened, 8, "#1", "agent x").
			add(55, events.PRMerged, 8, "#1", ""),
			60, []string{"#1 r1 pr8 pr seen 0 held 0 taken 30 ended 55 agent 300 free 1500 [after #44]"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, r := range Tasks(c.f.evs, at(c.now)) {
				got = append(got, roundOf(r))
			}
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

func TestAddTaskCounts(t *testing.T) {
	for _, c := range []struct {
		name                 string
		f                    *fixture
		taken, given, ranOut int
	}{
		{"given back", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimReleased, 0, "#1", ""), 1, 1, 0},
		{"ran out", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimExpired, 0, "#1", ""), 1, 0, 1},
		{"released after a pull request opened", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(20, events.PROpened, 5, "#1", "agent x").
			add(40, events.ClaimReleased, 0, "#1", ""), 1, 0, 0},
		{"takeover: one task taken, neither given back nor ran out", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(20, events.ClaimReleased, 0, "#1", "takeover").
			add(20, events.ClaimGranted, 0, "#1", "from builder-1").
			add(30, events.PROpened, 5, "#1", "agent x"), 1, 0, 0},
		{"takeover, then given back", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(20, events.ClaimReleased, 0, "#1", "takeover").
			add(20, events.ClaimGranted, 0, "#1", "from builder-1").
			add(30, events.ClaimReleased, 0, "#1", ""), 1, 1, 0},
		{"given back twice, taken twice", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(20, events.ClaimReleased, 0, "#1", "").
			add(30, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimExpired, 0, "#1", ""), 2, 1, 1},
		{"a person's pull request doesn't stop a give-back", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(20, events.PROpened, 9, "#1", "person octo").
			add(40, events.ClaimReleased, 0, "#1", ""), 1, 1, 0},
		{"PR opened just after the claim was given back (#307/#2754)", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimReleased, 0, "#1", "").
			add(41, events.PROpened, 5, "#1", "agent x"), 1, 0, 0},
		{"PR opened 59 minutes after counts, 61 doesn't", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimReleased, 0, "#1", "").
			add(99, events.PROpened, 5, "#1", "agent x").
			add(11, events.ClaimGranted, 0, "#2", "").
			add(20, events.ClaimReleased, 0, "#2", "").
			add(81, events.PROpened, 6, "#2", "agent x"), 2, 1, 0},
		{"claim pushes to a pull request already open", new(fixture).
			add(5, events.PROpened, 5, "#1", "agent x").
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimReleased, 0, "#1", ""), 1, 0, 0},
		{"pull request already merged doesn't cover a new claim", new(fixture).
			add(5, events.PROpened, 5, "#1", "agent x").
			add(8, events.PRMerged, 5, "#1", "agent x").
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimReleased, 0, "#1", ""), 1, 1, 0},
		{"no PR within the claim and an hour after is dropped", new(fixture).
			add(10, events.ClaimGranted, 0, "#1", "").
			add(40, events.ClaimExpired, 0, "#1", "").
			add(90, events.PROpened, 5, "#1", "person octo"), 1, 0, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			days := AddTaskCounts(nil, c.f.evs, at(100))
			if len(days) != 1 {
				t.Fatalf("days = %d, want 1", len(days))
			}
			d := days[0]
			if d.TasksTaken != c.taken || d.TasksGivenBack != c.given || d.TasksRanOut != c.ranOut {
				t.Errorf("taken/given/ran = %d/%d/%d, want %d/%d/%d", d.TasksTaken, d.TasksGivenBack, d.TasksRanOut, c.taken, c.given, c.ranOut)
			}
		})
	}
}

func TestAddTaskCountsTrimmedGrant(t *testing.T) {
	// The claim_granted was trimmed from the events kept: the release and
	// the expiry count nothing.
	f := new(fixture).
		add(40, events.ClaimReleased, 0, "#1", "").
		add(50, events.ClaimExpired, 0, "#2", "")
	if days := AddTaskCounts(nil, f.evs, at(100)); len(days) != 0 {
		t.Errorf("days = %+v, want none", days)
	}
}

func TestAddTaskCountsDays(t *testing.T) {
	// Taken before midnight UTC (minute 900 is 00:00 on 2 Nov), given back after.
	f := new(fixture).
		add(880, events.ClaimGranted, 0, "#1", "").
		add(960, events.ClaimReleased, 0, "#1", "")
	days := AddTaskCounts(nil, f.evs, at(2000))
	if len(days) != 2 || days[0].TasksTaken != 1 || days[0].TasksGivenBack != 0 || days[1].TasksTaken != 0 || days[1].TasksGivenBack != 1 {
		t.Errorf("days = %+v", days)
	}
}

func blockerRows(rows []BlockerDay) []string {
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%s %s %s tasks %d seconds %.0f", r.Date.Format("01-02"), r.Kind, r.Ref, r.Tasks, r.Seconds))
	}
	return out
}

func TestBlockers(t *testing.T) {
	for _, c := range []struct {
		name string
		f    *fixture
		now  int
		want []string
	}{
		{"three tasks waiting on one blocker", new(fixture).
			add(0, TaskHeld, 0, "#1", "after #44").
			add(10, TaskHeld, 0, "#2", "after #44").
			add(20, TaskHeld, 0, "#3", "after #44").
			add(50, events.ClaimDone, 0, "#44", ""),
			100, []string{"11-01 after #44 tasks 3 seconds 7200"}},
		{"a pull request blocker, noted again, ends when the task is taken", new(fixture).
			add(0, TaskHeld, 0, "#1", "files #7").
			add(5, TaskHeld, 0, "#1", "files #7").
			add(30, events.ClaimGranted, 0, "#1", "").
			add(60, events.PRMerged, 7, noTask, ""),
			100, []string{"11-01 files #7 tasks 1 seconds 1800"}},
		{"a wait across midnight", new(fixture).
			add(880, TaskHeld, 0, "#1", "after #44").
			add(960, events.ClaimDone, 0, "#44", ""),
			2000, []string{
				"11-01 after #44 tasks 1 seconds 1200",
				"11-02 after #44 tasks 0 seconds 3600",
			}},
		{"still waiting runs to now", new(fixture).
			add(0, TaskHeld, 0, "#1", "files #7"),
			10, []string{"11-01 files #7 tasks 1 seconds 600"}},
		{"a hold that isn't a blocker is ignored", new(fixture).
			add(0, TaskHeld, 0, "#1", "too_big"),
			10, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := blockerRows(Blockers(c.f.evs, at(c.now)))
			if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
				t.Errorf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(c.want, "\n"))
			}
		})
	}
}

// One reading of the person/agent mark for the stats and the merge brake
// (#1193): only "person <branch>" is a person's; no mark (the branch
// alone, even one starting with "person"), or another Detail, counts as an
// agent's.
func TestPersonPR(t *testing.T) {
	for detail, want := range map[string]bool{
		"person fix-typo":   true,
		"person ":           true,
		"agent claude/x":    false,
		"claude/x":          false,
		"personal/x":        false,
		"person":            false,
		"":                  false,
		"merged by octo 42": false,
	} {
		e := events.Event{Kind: events.PROpened, Detail: detail}
		if got := PersonPR(e); got != want {
			t.Errorf("PersonPR(%q) = %v, want %v", detail, got, want)
		}
		if got := isAgentPROpened(Event{Event: e}); got == want {
			t.Errorf("isAgentPROpened(%q) = %v, want %v", detail, got, !want)
		}
	}
}

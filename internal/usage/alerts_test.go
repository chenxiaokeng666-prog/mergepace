package usage

import (
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

var alertNow = time.Date(2026, 11, 22, 15, 0, 0, 0, time.UTC)

// daysWith is SpikeDays reported days of 100 before day, then day itself
// with u.
func daysWith(day time.Time, reported int, u float64) []DayUsage {
	var out []DayUsage
	for i := 1; i <= reported; i++ {
		out = append(out, DayUsage{Day: day.AddDate(0, 0, -i), Usage: 100, Reported: true})
	}
	return append(out, DayUsage{Day: day.Add(3 * time.Hour), Usage: u, Reported: true})
}

func kinds(list []Alert) []string {
	var out []string
	for _, a := range list {
		k := a.Kind
		if a.Cause != "" {
			k += ":" + a.Cause
		}
		out = append(out, k)
	}
	return out
}

func TestAlertSpike(t *testing.T) {
	t.Parallel()
	today := dayOf(alertNow)
	yesterday := today.AddDate(0, 0, -1)
	for _, tc := range []struct {
		name string
		days []DayUsage
		at   time.Time
		want bool
	}{
		{"over twice the median", daysWith(today, 14, 201), alertNow, true},
		{"just twice: not over", daysWith(today, 14, 200), alertNow, false},
		{"7 days of reports are enough", daysWith(today, 7, 201), alertNow, true},
		{"6 days of reports aren't", daysWith(today, 6, 201), alertNow, false},
		{"yesterday's spike stays today", daysWith(yesterday, 14, 500), alertNow, true},
		{"gone 24 hours after its day ended", daysWith(yesterday, 14, 500), today.AddDate(0, 0, 1), false},
		{"just before that, still there", daysWith(yesterday, 14, 500), today.AddDate(0, 0, 1).Add(-time.Second), true},
		{"a day without reports is no spike", append(daysWith(yesterday, 14, 100), DayUsage{Day: today, Usage: 999}), alertNow, false},
	} {
		got := Alerts(AlertNumbers{Days: tc.days}, tc.at)
		if (len(got) == 1 && got[0].Kind == AlertSpike) != tc.want || len(got) > 1 {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
	a := Alerts(AlertNumbers{Days: daysWith(today, 14, 250)}, alertNow)[0]
	if a.Day != "2026-11-22" || a.Usage != 250 || a.Median != 100 || a.Until == nil || !a.Until.Equal(today.AddDate(0, 0, 2)) || !strings.Contains(a.Sentence, "over twice") {
		t.Fatalf("spike: %+v", a)
	}
}

func TestAlertRunaway(t *testing.T) {
	t.Parallel()
	start := alertNow.Add(-4 * time.Hour)
	run := func(f func(*RunNumbers)) RunNumbers {
		r := RunNumbers{ID: "s-0000000001", Started: start, Ended: start.Add(time.Hour), Known: true, Used: 1000}
		f(&r)
		return r
	}
	for _, tc := range []struct {
		name string
		run  RunNumbers
		want string // the cause, "" for none
	}{
		{"over its per-run limit", run(func(r *RunNumbers) { r.Limit = 999 }), CauseRunLimit},
		{"at its per-run limit", run(func(r *RunNumbers) { r.Limit = 1000 }), ""},
		{"over 3 times its reservation", run(func(r *RunNumbers) { r.Reserved = 333 }), CauseReservation},
		{"at 3 times its reservation", run(func(r *RunNumbers) { r.Reserved = 1000.0 / 3 }), ""},
		{"over 3 hours", run(func(r *RunNumbers) { r.Ended = start.Add(3*time.Hour + time.Second) }), CauseHours},
		{"3 hours exactly", run(func(r *RunNumbers) { r.Ended = start.Add(3 * time.Hour) }), ""},
		{"never called in: no length", run(func(r *RunNumbers) { r.Ended = time.Time{} }), ""},
		{"over the shared cap", run(func(r *RunNumbers) { r.SharedCap, r.Report = 999, 42 }), CauseSharedCap},
		{"at the shared cap", run(func(r *RunNumbers) { r.SharedCap = 1000 }), ""},
		{"no cap", run(func(r *RunNumbers) { r.SharedCap = NoCap }), ""},
		{"usage not known", run(func(r *RunNumbers) { r.Known, r.Limit, r.Reserved, r.SharedCap = false, 1, 1, 1 }), ""},
	} {
		got := Alerts(AlertNumbers{Runs: []RunNumbers{tc.run}}, alertNow)
		switch {
		case tc.want == "" && len(got) != 0:
			t.Errorf("%s: %v", tc.name, kinds(got))
		case tc.want != "" && (len(got) != 1 || got[0].Cause != tc.want || got[0].Count != 1 || len(got[0].Runs) != 1):
			t.Errorf("%s: %v, want %s", tc.name, kinds(got), tc.want)
		}
	}
	shared := Alerts(AlertNumbers{Runs: []RunNumbers{run(func(r *RunNumbers) { r.SharedCap, r.Report = 999, 42 })}}, alertNow)[0]
	if len(shared.Reports) != 1 || shared.Reports[0] != 42 || !strings.Contains(shared.Sentence, "Ignore this report") {
		t.Fatalf("shared cap: %+v", shared)
	}

	// Grouped by cause: two runs over their limit make one alert; a run
	// with two causes is in both. It goes away 24 hours after the run's
	// last call.
	a := run(func(r *RunNumbers) { r.Limit = 1 })
	b := run(func(r *RunNumbers) {
		r.ID, r.Limit, r.Reserved, r.Started, r.Ended = "s-0000000002", 1, 1, start.Add(time.Hour), alertNow.Add(-time.Minute)
	})
	got := Alerts(AlertNumbers{Runs: []RunNumbers{a, b}}, alertNow)
	if len(got) != 2 || got[0].Cause != CauseRunLimit || got[0].Count != 2 || got[0].Runs[0] != "s-0000000002" || !got[0].Since.Equal(start) ||
		!got[0].Until.Equal(alertNow.Add(-time.Minute).Add(AlertKeep)) || got[1].Cause != CauseReservation || got[1].Count != 1 || !strings.HasPrefix(got[0].Sentence, "2 runs") {
		t.Fatalf("grouped: %+v", got)
	}
	if got := Alerts(AlertNumbers{Runs: []RunNumbers{a}}, a.Ended.Add(AlertKeep)); len(got) != 0 {
		t.Fatalf("24 hours after the run: %v", kinds(got))
	}
	if got := Alerts(AlertNumbers{Runs: []RunNumbers{a}}, a.Ended.Add(AlertKeep-time.Second)); len(got) != 1 {
		t.Fatalf("just before 24 hours: %v", kinds(got))
	}
}

func TestAlertSameFailure(t *testing.T) {
	t.Parallel()
	at := func(m int) time.Time { return alertNow.Add(time.Duration(m-60) * time.Minute) }
	ev := func(m int, kind string, detail string) events.Event {
		return events.Event{At: at(m), Repo: "acme/app", Kind: kind, PR: 7, Detail: detail}
	}
	failTwice := []events.Event{
		ev(0, events.PROpened, ""),
		ev(1, events.TestRun, "go test ./... failure 3"),
		ev(2, events.PRPushed, "bbbbbbbbbbbb"),
		ev(3, events.TestRun, "go test ./... failure 4"),
		ev(3, events.TestRun, "lint success 1"),
	}
	got := Alerts(AlertNumbers{Events: failTwice}, alertNow)
	if len(got) != 1 || got[0].Kind != AlertSameFailure || got[0].PR != 7 || got[0].Name != "go test ./..." || !got[0].Since.Equal(at(3)) || got[0].Until != nil ||
		strings.Contains(got[0].Sentence, "go test") {
		t.Fatalf("failed twice: %+v", got)
	}
	for name, evs := range map[string][]events.Event{
		// Just under: the failure on one commit only, or twice on the same
		// commit, or another run failing on the next commit.
		"once":                failTwice[:2],
		"twice on one commit": {ev(0, events.PROpened, ""), ev(1, events.TestRun, "go test ./... failure 3"), ev(2, events.TestRun, "go test ./... failure 3")},
		"another run":         {ev(1, events.TestRun, "go test ./... failure 3"), ev(2, events.PRPushed, "b"), ev(3, events.TestRun, "lint failure 3")},
		"not in a row":        {ev(1, events.TestRun, "go test ./... failure 3"), ev(2, events.PRPushed, "b"), ev(3, events.PRPushed, "c"), ev(4, events.TestRun, "go test ./... failure 3")},
		// Its cause ended: it passed again, or the pull request closed.
		"passed":   append(append([]events.Event(nil), failTwice...), ev(5, events.TestRun, "go test ./... success 4")),
		"merged":   append(append([]events.Event(nil), failTwice...), ev(5, events.PRMerged, "")),
		"closed":   append(append([]events.Event(nil), failTwice...), ev(5, events.PRClosed, "")),
		"unparsed": {ev(1, events.TestRun, "failure"), ev(2, events.PRPushed, "b"), ev(3, events.TestRun, "failure")},
	} {
		if got := Alerts(AlertNumbers{Events: evs}, alertNow); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// Passing, then failing twice again on the next two commits, brings it back.
	again := append(append([]events.Event(nil), failTwice...), ev(4, events.PRPushed, "c"), ev(5, events.TestRun, "go test ./... failure 2"))
	if got := Alerts(AlertNumbers{Events: again}, alertNow); len(got) != 1 || !got[0].Since.Equal(at(5)) {
		t.Fatalf("three in a row: %+v", got)
	}
}

func TestAlertGivenBack(t *testing.T) {
	t.Parallel()
	at := func(h float64) time.Time { return alertNow.Add(time.Duration(h * float64(time.Hour))) }
	ev := func(h float64, kind string, detail string) events.Event {
		return events.Event{At: at(h), Repo: "acme/app", Kind: kind, Task: "#5", Detail: detail}
	}
	twice := []events.Event{
		ev(-5, events.ClaimGranted, ""),
		ev(-4, events.ClaimReleased, ""),
		ev(-3, events.ClaimGranted, ""),
		ev(-2, events.ClaimReleased, ""),
	}
	got := Alerts(AlertNumbers{Events: twice}, alertNow)
	if len(got) != 1 || got[0].Kind != AlertGivenBack || got[0].Task != "#5" || got[0].Count != 2 || !got[0].Since.Equal(at(-2)) || !got[0].Until.Equal(at(-2).Add(AlertKeep)) {
		t.Fatalf("given back twice: %+v", got)
	}
	pr := func(h float64, kind string) events.Event {
		e := ev(h, kind, "agent feat/5")
		e.PR = 9
		return e
	}
	for name, evs := range map[string][]events.Event{
		"once": twice[:2],
		// A claim that ran out isn't given back.
		"ran out": {twice[0], twice[1], twice[2], ev(-2, events.ClaimExpired, "")},
		// Taken over by the same owner.
		"takeover": {twice[0], twice[1], twice[2], ev(-2, events.ClaimReleased, "takeover by b1")},
		// Released after opening a pull request: a hand-off.
		"pull request during the claim": {twice[0], twice[1], twice[2], pr(-2.5, events.PROpened), twice[3]},
		"pull request just after":       {twice[0], twice[1], twice[2], twice[3], pr(-1.5, events.PROpened)},
		// A fix round on a pull request still open.
		"fix round": {pr(-6, events.PROpened), twice[0], twice[1], twice[2], twice[3]},
		// Done since.
		"done": {twice[0], twice[1], twice[2], twice[3], ev(-1, events.ClaimDone, "")},
	} {
		if got := Alerts(AlertNumbers{Events: evs}, alertNow); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
	}
	// One-off: gone 24 hours after the second give-back.
	if got := Alerts(AlertNumbers{Events: twice}, at(-2).Add(AlertKeep)); len(got) != 0 {
		t.Fatalf("24 hours after: %+v", got)
	}
	if got := Alerts(AlertNumbers{Events: twice}, at(-2).Add(AlertKeep-time.Second)); len(got) != 1 {
		t.Fatalf("just before 24 hours: %+v", got)
	}
	// A pull request opened earlier and closed before the claims doesn't
	// make them hand-offs.
	closedFirst := append([]events.Event{pr(-8, events.PROpened), pr(-7, events.PRClosed)}, twice...)
	if got := Alerts(AlertNumbers{Events: closedFirst}, alertNow); len(got) != 1 {
		t.Fatalf("closed pull request before: %+v", got)
	}
}

// Every alert at once comes in its kind's order, and only usage spikes and
// runaway runs count as usage.
func TestAlertsOrderAndUsage(t *testing.T) {
	t.Parallel()
	if !AboutUsage(AlertSpike) || !AboutUsage(AlertRunaway) || AboutUsage(AlertSameFailure) || AboutUsage(AlertGivenBack) || AboutUsage(AlertReviewRounds) || AboutUsage("") {
		t.Fatal("AboutUsage")
	}
	run := RunNumbers{ID: "s-1", Started: alertNow.Add(-5 * time.Hour), Ended: alertNow, Known: true, Used: 10, Limit: 1}
	evs := []events.Event{
		{At: alertNow.Add(-3 * time.Hour), Kind: events.ClaimGranted, Task: "#5"},
		{At: alertNow.Add(-2 * time.Hour), Kind: events.ClaimReleased, Task: "#5"},
		{At: alertNow.Add(-2 * time.Hour), Kind: events.ClaimGranted, Task: "#5"},
		{At: alertNow.Add(-time.Hour), Kind: events.ClaimReleased, Task: "#5"},
		{At: alertNow.Add(-3 * time.Hour), Kind: events.TestRun, PR: 3, Detail: "t failure 1"},
		{At: alertNow.Add(-2 * time.Hour), Kind: events.PRPushed, PR: 3, Detail: "x"},
		{At: alertNow.Add(-time.Hour), Kind: events.TestRun, PR: 3, Detail: "t failure 1"},
		{At: alertNow.Add(time.Hour), Kind: events.ClaimGranted, Task: "#6"}, // after now: ignored
	}
	aside := []SetAsideTask{{Task: "#7", Rounds: 3, Since: alertNow.Add(-time.Hour)}}
	got := kinds(Alerts(AlertNumbers{Days: daysWith(dayOf(alertNow), 14, 300), Runs: []RunNumbers{run}, Events: evs, SetAside: aside}, alertNow))
	want := []string{AlertSpike, AlertRunaway + ":" + CauseRunLimit, AlertRunaway + ":" + CauseHours, AlertSameFailure, AlertGivenBack, AlertReviewRounds}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order: %v, want %v", got, want)
	}
}

// #316: a task set aside after too many review rounds is an alert of its
// own, the newest first, naming the task; a ref that isn't an issue stays
// out of the sentence.
func TestAlertReviewRounds(t *testing.T) {
	t.Parallel()
	got := Alerts(AlertNumbers{SetAside: []SetAsideTask{
		{Task: "#7", Rounds: 3, Since: alertNow.Add(-2 * time.Hour)},
		{Task: "fix/login", Rounds: 4, Since: alertNow.Add(-time.Hour)},
		{Task: "#8"}, // no rounds: not set aside
	}}, alertNow)
	if len(got) != 2 {
		t.Fatalf("alerts %+v", got)
	}
	if a := got[0]; a.Kind != AlertReviewRounds || a.Task != "fix/login" || a.Count != 4 || a.Until != nil ||
		strings.Contains(a.Sentence, "fix/login") || !strings.HasPrefix(a.Sentence, "A task had 4 review rounds") {
		t.Fatalf("newest: %+v", a)
	}
	if a := got[1]; a.Task != "#7" || !strings.HasPrefix(a.Sentence, "#7 had 3 review rounds, so it is set aside") || !strings.Contains(a.Sentence, "hand it out again") {
		t.Fatalf("issue: %+v", a)
	}
	if len(Alerts(AlertNumbers{}, alertNow)) != 0 {
		t.Fatal("alerts with no tasks set aside")
	}
}

package stats

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

func fileRows(rows []FileDay) []string {
	var out []string
	for _, r := range rows {
		out = append(out, fmt.Sprintf("%s %s most %d pulls %d tasks %d seconds %.0f", r.Date.Format("01-02"), r.Path, r.MostAtOnce, r.Pulls, r.Tasks, r.Seconds))
	}
	return out
}

func TestFiles(t *testing.T) {
	pr := func(n, from, to int, files ...string) FilePull {
		p := FilePull{Repo: "acme/app", PR: n, Opened: at(from), Files: files}
		if to >= 0 {
			p.Ended = at(to)
		}
		return p
	}
	for _, c := range []struct {
		name  string
		pulls []FilePull
		f     *fixture
		tasks []FileTask
		now   int
		want  []string
	}{
		{"three overlapping on one path",
			[]FilePull{pr(1, 0, 100, "a.go"), pr(2, 10, 90, "a.go", "b.go"), pr(3, 20, 50, "a.go")},
			new(fixture), nil, 200,
			[]string{"11-01 a.go most 3 pulls 3 tasks 0 seconds 0"}},
		{"one after another is 1",
			[]FilePull{pr(1, 0, 50, "a.go"), pr(2, 50, 100, "a.go")},
			new(fixture), nil, 200, nil},
		{"a task waiting on a clash path",
			[]FilePull{pr(1, 0, 100, "a.go", "x.go"), pr(2, 10, 100, "a.go")},
			new(fixture).add(20, TaskHeld, 0, "#9", "files #1").add(80, events.PRMerged, 1, noTask, ""),
			[]FileTask{{"acme/app", "#9", []string{"a.go"}}}, 200,
			[]string{"11-01 a.go most 2 pulls 2 tasks 1 seconds 3600"}},
		{"still open runs to now",
			[]FilePull{pr(1, 0, -1, "a.go"), pr(2, 10, -1, "a.go")},
			new(fixture), nil, 20,
			[]string{"11-01 a.go most 2 pulls 2 tasks 0 seconds 0"}},
		{"across midnight",
			[]FilePull{pr(1, 800, 1500, "a.go"), pr(2, 850, 950, "a.go")},
			new(fixture), nil, 3000,
			[]string{
				"11-01 a.go most 2 pulls 2 tasks 0 seconds 0",
				"11-02 a.go most 2 pulls 2 tasks 0 seconds 0",
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := fileRows(Files(c.pulls, c.f.evs, c.tasks, at(c.now)))
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestBreaks(t *testing.T) {
	for _, c := range []struct {
		name string
		f    *fixture
		now  int
		want []string
		days []string
	}{
		{"with a pull request, then green",
			new(fixture).add(10, events.MainRed, 5, noTask, "abc123").add(70, events.MainGreen, 0, noTask, "def456"),
			200, []string{"#5 abc123 10-70"}, []string{"11-01 breaks 1 red 3600 after 3600"}},
		{"without a pull request",
			new(fixture).add(10, events.MainRed, 0, noTask, "abc123").add(70, events.MainGreen, 0, noTask, ""),
			200, nil, []string{"11-01 breaks 0 red 3600 after 0"}},
		{"unnamed red, then a named one: after merge from the named",
			new(fixture).add(10, events.MainRed, 0, noTask, "a").add(40, events.MainRed, 6, noTask, "b").add(70, events.MainGreen, 0, noTask, ""),
			200, []string{"#6 b 40-70"}, []string{"11-01 breaks 1 red 3600 after 1800"}},
		{"red across midnight",
			new(fixture).add(840, events.MainRed, 7, noTask, "c").add(1500, events.MainGreen, 0, noTask, ""),
			2000, []string{"#7 c 840-1500"}, []string{"11-01 breaks 1 red 3600 after 3600", "11-02 breaks 0 red 36000 after 36000"}},
		{"still red at now",
			new(fixture).add(10, events.MainRed, 8, noTask, "d"),
			40, []string{"#8 d 10-open"}, []string{"11-01 breaks 1 red 1800 after 1800"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var got []string
			for _, b := range Breaks(c.f.evs) {
				to := "open"
				if !b.To.IsZero() {
					to = minutes(b.To)
				}
				got = append(got, fmt.Sprintf("#%d %s %s-%s", b.PR, b.Commit, minutes(b.From), to))
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("breaks: got %q, want %q", got, c.want)
			}
			var days []string
			for _, d := range AddBreaks(nil, c.f.evs, at(c.now)) {
				days = append(days, fmt.Sprintf("%s breaks %d red %.0f after %.0f", d.Date.Format("01-02"), d.MainBreaks, d.MainRedSeconds, d.MainRedSecondsAfterMerge))
			}
			if !reflect.DeepEqual(days, c.days) {
				t.Errorf("days: got %q, want %q", days, c.days)
			}
		})
	}
}

// Failing is the one measure of how long main's tests failed: the time
// after the merges that broke main, as Sentence says it (#2923).
func TestMainTotalsFailing(t *testing.T) {
	t.Parallel()
	m := MainTotals{Merges: 10, Red: 330 * time.Minute, RedAfterMerge: 252 * time.Minute}
	if got := m.Failing(); got != Duration(252*time.Minute) {
		t.Errorf("Failing = %q", got)
	}
	if s := m.Sentence(); !strings.Contains(s, "failed for "+m.Failing()+" after them") {
		t.Errorf("Sentence = %q", s)
	}
}

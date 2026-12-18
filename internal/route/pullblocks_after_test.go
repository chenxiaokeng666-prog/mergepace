package route

import (
	"context"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

// afterBlocksFake: PR #7 says it fixes #30; #20 and #21 wait only for #30
// ("After: #30"); every task has its own files.
func afterBlocksFake(bodies map[int]string) *fake {
	f := &fake{
		issues: []github.Issue{
			{Number: 30, Title: "First", Body: "Paths: a/**"},
			{Number: 20, Title: "Second", Body: "Paths: b/**\n" + bodies[20]},
			{Number: 21, Title: "Third", Body: "Paths: c/**\n" + bodies[21]},
		},
		open:   []github.PullRequest{samePull(7, "claude/30-first", "claude[bot]", 30)},
		files:  map[int][]string{7: {"a/x.go"}},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
	return f
}

func queueBlocks(t *testing.T, f *fake, states map[int]string) ([]PullBlock, *stateFake) {
	t.Helper()
	sf := &stateFake{fake: f, states: states, missing: map[int]bool{}}
	r := newRouter(t, f)
	r.Src = sf
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	return q.PullBlocks, sf
}

func TestQueueCountsTasksWaitingOnlyForAnOpenPullThroughAfter(t *testing.T) {
	t.Parallel()
	f := afterBlocksFake(map[int]string{20: "After: #30", 21: "After: #30"})
	blocks, _ := queueBlocks(t, f, map[int]string{30: "open"})
	if len(blocks) != 1 || blocks[0].PR != 7 || !slices.Equal(blocks[0].Tasks, []string{"#20", "#21"}) {
		t.Fatalf("pull blocks: %+v, want #20 and #21 under PR #7", blocks)
	}
}

func TestQueueAfterCountsNeedOneOpenPull(t *testing.T) {
	t.Parallel()
	pull := func(n, closes int) github.PullRequest {
		return samePull(n, "claude/x", "claude[bot]", closes)
	}
	cases := map[string]struct {
		bodies map[int]string
		mutate func(f *fake)
		states map[int]string
	}{
		"two tasks with different pull requests": {
			bodies: map[int]string{20: "After: #30, #31"},
			mutate: func(f *fake) {
				f.issues = append(f.issues, github.Issue{Number: 31, Title: "Other", Body: "Paths: d/**"})
				f.open = append(f.open, pull(8, 31))
				f.files[8] = []string{"d/y.go"}
			},
		},
		"no open pull request": {
			bodies: map[int]string{20: "After: #30"},
			mutate: func(f *fake) { f.open, f.files = nil, nil },
			states: map[int]string{30: "open"},
		},
		"a number that doesn't exist": {
			bodies: map[int]string{20: "After: #30, #99"},
		},
		"done elsewhere": {
			bodies: map[int]string{20: "After: #30"},
			mutate: func(f *fake) {
				m := merged(3)
				m.Number, m.Closes, m.BaseRef = 2, []int{30}, "main"
				f.recent = append(f.recent, m)
			},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := afterBlocksFake(c.bodies)
			if c.mutate != nil {
				c.mutate(f)
			}
			states := c.states
			if states == nil {
				states = map[int]string{30: "open", 31: "open"}
			}
			blocks, _ := queueBlocks(t, f, states)
			for _, b := range blocks {
				if slices.Contains(b.Tasks, "#20") {
					t.Fatalf("#20 counted under %+v", b)
				}
			}
		})
	}
}

func TestQueueAfterCountsMakeNoExtraRead(t *testing.T) {
	t.Parallel()
	f := afterBlocksFake(map[int]string{20: "After: #30", 21: "After: #30"})
	sf := &stateFake{fake: f, states: map[int]string{30: "open"}}
	r := newRouter(t, f)
	r.Src = sf
	ctx := context.Background()
	if _, err := r.Queue(ctx, "acme/app"); err != nil {
		t.Fatal(err)
	}
	reads, pulls := sf.reads, f.pulls
	// The same blocks come from the snapshot already held: a second queue
	// reads nothing more.
	if _, err := r.Queue(ctx, "acme/app"); err != nil {
		t.Fatal(err)
	}
	if sf.reads != reads || f.pulls != pulls {
		t.Fatalf("second queue read more: issue states %d→%d, pulls %d→%d", reads, sf.reads, pulls, f.pulls)
	}
}

func TestAfterOnlyPR(t *testing.T) {
	t.Parallel()
	open := []InFlight{
		{PR: 7, closes: []int{30}},
		{PR: 8, closes: []int{31}, doneBy: 3},
		{PR: 9, closes: []int{32}},
		{PR: 10, closes: []int{32}},
		{holds: "#40"}, // a claim, no pull request
	}
	aside := map[int]bool{7: false}
	cases := []struct {
		waits string
		want  int
		aside map[int]bool
	}{
		{"#30", 7, aside},
		{"#30", 0, map[int]bool{7: true}},
		{"#31", 0, aside},
		{"#32", 0, aside}, // two pull requests close it
		{"#30, #31", 0, aside},
		{"#30 (can't read it)", 0, aside},
		{"#30 (doesn't exist)", 0, aside},
		{"each other: #30, #40", 0, aside},
		{"", 0, aside},
	}
	for _, c := range cases {
		if got := afterOnlyPR(c.waits, open, c.aside); got != c.want {
			t.Errorf("afterOnlyPR(%q, aside %v) = %d, want %d", c.waits, c.aside, got, c.want)
		}
	}
}

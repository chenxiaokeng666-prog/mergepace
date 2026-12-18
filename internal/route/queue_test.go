package route

import (
	"context"
	"errors"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

// asideFake: PR #36 closes #40 and changes a/x.go; #41 needs the same file.
func asideFake() *fake {
	f := &fake{
		issues: []github.Issue{
			{Number: 40, Title: "Set aside", Body: "Paths: a/x.go"},
			{Number: 41, Title: "Waiting", Body: "Paths: a/x.go"},
		},
		open:   []github.PullRequest{samePull(36, "claude/40-work", "claude[bot]", 40)},
		files:  map[int][]string{36: {"a/x.go"}},
		recent: []github.PullRequest{merged(1), merged(1.5), merged(2)},
	}
	return f
}

func asideRouter(t *testing.T, h TaskHolds) *Router {
	t.Helper()
	r := newRouter(t, asideFake())
	r.Holds = h
	return r
}

func claimFiles(t *testing.T, r *Router) Result {
	t.Helper()
	res, err := r.Claim(context.Background(), "acme/app", "octo/builder-2", "#41", []string{"a/x.go"})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

// A task set aside after too many review rounds: its open pull request holds
// no files, so another task sharing one is handed out and counted (#4634).
func TestSetAsideFreesFiles(t *testing.T) {
	t.Parallel()
	lim := TaskLimits{ReviewRounds: 3}
	r := asideRouter(t, holdsFake{lim: lim, rounds: map[string]int{"#40": 3}})
	res := next(t, r, "builder-2")
	if res.Status != Assigned || res.Task == nil || res.Task.Ref != "#41" {
		t.Fatalf("got %+v, want #41 handed out", res)
	}
	r = asideRouter(t, holdsFake{lim: lim, rounds: map[string]int{"#40": 3}})
	q, err := r.Queue(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if q.Ready != 1 || len(q.SetAside) != 1 || q.SetAside[0] != 36 || len(q.PullBlocks) != 0 {
		t.Fatalf("queue: ready %d, set aside %v, blocks %v", q.Ready, q.SetAside, q.PullBlocks)
	}
	st, err := r.Status(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if len(st.InFlight) != 1 || st.InFlight[0].SetAside != SetAsideNote {
		t.Fatalf("in flight: %+v", st.InFlight)
	}
	if c := claimFiles(t, r); c.Status != Assigned {
		t.Fatalf("claim: %+v", c)
	}
}

// Below the limit the pull request holds its files, as ever; so it does when
// the rounds can't be read (fail closed), and again after "Hand it out
// again" clears them.
func TestSetAsideStillHolds(t *testing.T) {
	t.Parallel()
	lim := TaskLimits{ReviewRounds: 3}
	for name, h := range map[string]holdsFake{
		"below the limit":  {lim: lim, rounds: map[string]int{"#40": 2}},
		"unread":           {err: errors.New("database down")},
		"handed out again": {lim: lim, rounds: map[string]int{}},
	} {
		r := asideRouter(t, h)
		if c := claimFiles(t, r); c.Status != Conflict {
			t.Errorf("%s: claim %+v, want a conflict with PR #36", name, c)
		}
		q, err := r.Queue(context.Background(), "acme/app")
		if err != nil {
			t.Fatal(err)
		}
		if len(q.SetAside) != 0 {
			t.Errorf("%s: set aside %v", name, q.SetAside)
		}
		if st, err := r.Status(context.Background(), "acme/app"); err != nil || st.InFlight[0].SetAside != "" {
			t.Errorf("%s: in flight %+v (%v)", name, st.InFlight, err)
		}
	}
}

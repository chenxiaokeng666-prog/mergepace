package route

import (
	"context"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/github"
)

// oneAtATimeFake has task #20 changing internal/web/settings.go and an
// agent's open pull request #7 changing internal/web/api.go: their files
// don't overlap.
func oneAtATimeFake() *fake {
	f := baseFake()
	f.issues = []github.Issue{{Number: 20, Title: "Settings page", Body: "Paths: internal/web/settings.go"}}
	f.open = []github.PullRequest{samePull(7, "claude/5-api", "claude[bot]")}
	f.files = map[int][]string{7: {"internal/web/api.go"}}
	return f
}

// A listed glob counts as one file: while an agent's pull request changes
// a file it matches, a task whose Paths match it waits, with the code and
// the file.
func TestOneAtATimeHolds(t *testing.T) {
	t.Parallel()
	r := newRouter(t, oneAtATimeFake())
	r.Config.Routing.OneAtATime = []string{"go.sum", "internal/web/*.go"}
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Wait || res.Why != FilesInUse || len(res.Skipped) != 1 {
		t.Fatalf("got %+v, want wait files_in_use with one skip", res)
	}
	s := res.Skipped[0]
	if s.Task != "#20" || s.Kind != SkipOneAtATime || !slices.Equal(s.Conflicts, []string{"internal/web/api.go"}) || !slices.Equal(s.Blockers, []string{"#7"}) {
		t.Errorf("skip %+v", s)
	}
	if h := s.Held(); len(h) != 1 || h[0].Detail != "one_at_a_time internal/web/api.go" || h[0].Key != "one_at_a_time internal/web/api.go #7" {
		t.Errorf("held %+v", h)
	}
}

// Nothing is held without the setting, by a person's pull request, by a
// pull request that changes no listed file, or by an entry the task's
// Paths don't match.
func TestOneAtATimeNotHeld(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		list []string
		edit func(*fake)
	}{
		{"no setting", nil, nil},
		{"a person's pull request", []string{"internal/web/*.go"}, func(f *fake) {
			f.open = []github.PullRequest{samePull(7, "feature/api", "octo")}
		}},
		{"no listed file changed", []string{"internal/web/*.go"}, func(f *fake) { f.files[7] = []string{"docs/api.md"} }},
		{"the task's Paths don't match", []string{"internal/web/api.go"}, nil},
	} {
		f := oneAtATimeFake()
		if tc.edit != nil {
			tc.edit(f)
		}
		r := newRouter(t, f)
		r.Config.Routing.OneAtATime = tc.list
		res, err := r.Next(context.Background(), "acme/app", "builder-1")
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != Assigned || res.Task.Ref != "#20" {
			t.Errorf("%s: got %+v, want #20", tc.name, res)
		}
	}
}

// A task without Paths is never held by the setting, whatever it lists.
func TestOneAtATimeNoPathsUnaffected(t *testing.T) {
	t.Parallel()
	f := oneAtATimeFake()
	f.issues = []github.Issue{{Number: 22, Title: "Docs", Body: "no paths here"}}
	r := newRouter(t, f)
	r.Config.Routing.OneAtATime = []string{"**"}
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != Assigned || res.Task.Ref != "#22" {
		t.Errorf("got %+v, want #22", res)
	}
}

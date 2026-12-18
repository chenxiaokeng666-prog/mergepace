package stats

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/usage"
)

// groupRounds is one finished, merged round 1 per task: n tasks numbered
// #1 to #n in each of repos, of tier, using tokens each.
func groupRounds(tier string, tokens float64, n int, repos ...string) []TaskSample {
	var out []TaskSample
	for _, repo := range repos {
		for i := range n {
			u := tokens
			out = append(out, TaskSample{Repo: repo, Task: fmt.Sprintf("#%d", i+1), Round: 1, Taken: wnow.Add(-time.Duration(len(out)+1) * time.Hour),
				Tier: tier, Area: "internal", Size: "1", Usage: &u, Merged: true})
		}
	}
	return out
}

// A repository with fewer than 5 finished tasks of a tier gets a group-4
// row from its project's tasks and a group-5 row from its organization's;
// one with 5 or more of its own gets neither (its group-3 row stands). The
// same task number in two repositories is two tasks.
func TestGroupEstimates(t *testing.T) {
	t.Parallel()
	// Project: acme/app's 2 tasks and acme/lib's 3, all numbered from #1:
	// 5 tasks, not 3.
	project := append(groupRounds("strong", 100, 2, "acme/app"), groupRounds("strong", 100, 3, "acme/lib")...)
	// Organization: the project's, and 5 light tasks in acme/web.
	org := append(append([]TaskSample{}, project...), groupRounds("light", 30, 5, "Acme/Web")...)
	got := GroupEstimates("Acme/App", project, org, wnow)
	type key struct {
		tier, area, size, confidence string
		group, samples               int
		median                       int64
	}
	var keys []key
	for _, g := range got {
		if g.Role != usage.RoleBuilder {
			t.Errorf("role %q", g.Role)
		}
		keys = append(keys, key{g.Tier, g.Area, g.Size, g.Estimate.Confidence, g.Group, g.Estimate.Samples, g.Estimate.Median})
	}
	want := []key{
		{"strong", "", "", usage.ConfidenceFair, EstimateByProject, 5, 100},
		{"light", "", "", usage.ConfidenceFair, EstimateByOrg, 5, 30},
		{"strong", "", "", usage.ConfidenceFair, EstimateByOrg, 5, 100},
	}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("got %+v\nwant %+v", keys, want)
	}

	// 4 tasks of the project: too few for group 4; the organization's 5
	// still give group 5.
	if got := GroupEstimates("acme/app", project[1:], org, wnow); len(got) != 2 || got[0].Group != EstimateByOrg || got[1].Group != EstimateByOrg {
		t.Fatalf("4 project tasks: %+v, want only group-5 rows", got)
	}
	// acme/lib has 5 strong tasks of its own once it has 2 more: group 3,
	// so no project or organization row for strong.
	mine := append(append([]TaskSample{}, project...), groupRounds("strong", 900, 2, "acme/lib")...)
	for i := range mine[len(mine)-2:] {
		mine[len(mine)-2+i].Task = fmt.Sprintf("#%d", 10+i)
	}
	for _, g := range GroupEstimates("acme/lib", mine, mine, wnow) {
		t.Errorf("acme/lib has its own: got %+v", g)
	}
	if got := GroupEstimates("acme/app", nil, nil, wnow); got != nil {
		t.Fatalf("no rounds: %+v", got)
	}
}

// groupUsage is an EstimateStore and GroupSampleStore in memory.
type groupUsage struct {
	own, project, org []TaskSample
	fail              error
	saved             []EstimateRow
	since             time.Time
}

func (g *groupUsage) UsageInputs(context.Context, string, time.Time) (UsageInputs, error) {
	return UsageInputs{}, nil
}
func (g *groupUsage) SaveUsage(context.Context, UsageRows) error {
	return errors.New("SaveUsageShown should be called")
}
func (g *groupUsage) SaveUsageShown(context.Context, UsageRows, []TaskShown) error { return nil }
func (g *groupUsage) TaskSamples(context.Context, string, time.Time) ([]TaskSample, error) {
	return g.own, nil
}
func (g *groupUsage) GroupSamples(_ context.Context, _ string, since time.Time) ([]TaskSample, []TaskSample, error) {
	g.since = since
	if g.fail != nil {
		return nil, nil, g.fail
	}
	return g.project, g.org, nil
}
func (g *groupUsage) SaveEstimates(_ context.Context, _ string, list []EstimateRow, _ time.Time) error {
	g.saved = list
	return nil
}

// A refresh saves the project's and organization's rows with the
// repository's own; a failed read of them still saves its own, and is
// logged.
func TestRefreshSavesGroupEstimates(t *testing.T) {
	t.Parallel()
	own := groupRounds("standard", 50, 5, "")
	project := append(groupRounds("strong", 100, 2, "acme/app"), groupRounds("strong", 100, 3, "acme/lib")...)
	for _, fail := range []error{nil, errors.New("database down")} {
		f := &fakeStore{evs: map[string][]Event{}}
		w, _ := newWorker(f)
		var logged []string
		var mu sync.Mutex
		w.Log = func(msg string, _ ...any) {
			mu.Lock()
			defer mu.Unlock()
			logged = append(logged, msg)
		}
		g := &groupUsage{own: own, project: project, org: project, fail: fail}
		w.Usage = g
		if err := w.Refresh(context.Background(), "acme/app", wnow); err != nil {
			t.Fatalf("fail %v: refresh: %v", fail, err)
		}
		var groups []int
		for _, r := range g.saved {
			groups = append(groups, r.Group)
		}
		want := []int{EstimateByTier, EstimateByArea, EstimateBySize, EstimateByProject, EstimateByOrg}
		if fail != nil {
			want = want[:3]
			mu.Lock()
			if !slices.ContainsFunc(logged, func(m string) bool { return m != "" }) {
				t.Errorf("a failed read wasn't logged")
			}
			mu.Unlock()
		}
		if !reflect.DeepEqual(groups, want) {
			t.Errorf("fail %v: saved groups %v, want %v", fail, groups, want)
		}
		if !g.since.Equal(wnow.Add(-EstimateWindow)) {
			t.Errorf("group samples read since %v, want 90 days back", g.since)
		}
	}
}

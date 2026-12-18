package web

import (
	"context"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// Pull requests that change the same files wait for the older ones, and
// only for those; a pull request with its own files waits for none.
func TestFillWaitsFor(t *testing.T) {
	t.Parallel()
	fl := []route.InFlight{
		{PR: 10, Paths: []string{"a.go"}},
		{PR: 11, Paths: []string{"a.go", "b.go"}},
		{PR: 12, Paths: []string{"b.go"}},
		{PR: 13, Paths: []string{"z.go"}},
		{PR: 0, Paths: []string{"a.go"}},
	}
	prs := []stuck.PR{{Number: 10}, {Number: 11}, {Number: 12}, {Number: 13}}
	fillWaitsFor(prs, fl)
	want := [][]int{nil, {10}, {11}, nil}
	for i, p := range prs {
		if !slices.Equal(p.WaitsFor, want[i]) {
			t.Fatalf("#%d waits for %v, want %v", p.Number, p.WaitsFor, want[i])
		}
	}
}

// stuckPRs fills WaitsFor from the router's open pull requests.
func TestStuckPRsFillsWaitsFor(t *testing.T) {
	t.Parallel()
	h := newDispatchHost(t)
	app := h.app
	for _, n := range []int{1, 2} {
		a := conflictedAnswer()
		a.PR = n
		app.keepAnswer(a)
	}
	st := route.Status{InFlight: []route.InFlight{
		{Source: "PR #1", PR: 1, Branch: "agent/a", Paths: []string{"x.go"}},
		{Source: "PR #2", PR: 2, Branch: "agent/b", Paths: []string{"x.go"}},
	}}
	got := map[int][]int{}
	for _, p := range app.stuckPRs(context.Background(), "acme/app", st, nil) {
		got[p.Number] = p.WaitsFor
	}
	if len(got[1]) != 0 || !slices.Equal(got[2], []int{1}) {
		t.Fatalf("waits for: %v", got)
	}
}

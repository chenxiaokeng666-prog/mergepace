package web

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// The train puts a pull request that others wait for first (#6552) and says
// so; with no holds the order is oldest first, as before.
func TestTrainHoldersGoFirst(t *testing.T) {
	t.Parallel()
	order := func(waiting map[int]int) []int {
		app, _, mem, _ := trainSite(t)
		app.train().waiting = func(context.Context, string) map[int]int { return waiting }
		ready(app, 1, 2)
		var got []int
		for _, p := range running(t, mem).Pulls {
			got = append(got, p.PR)
		}
		return got
	}
	if got := order(map[int]int{2: 3}); !slices.Equal(got, []int{2, 1}) {
		t.Errorf("holder #2 should go first: %v", got)
	}
	if got := order(nil); !slices.Equal(got, []int{1, 2}) {
		t.Errorf("no holds keep the order: %v", got)
	}
}

func TestTrainLineSaysWhoGoesFirst(t *testing.T) {
	t.Parallel()
	app, _, _, _ := trainSite(t)
	ctx := context.Background()
	app.trainBusy("acme/app") // another copy builds meanwhile
	ready(app, 1, 2)
	app.train().waiting = func(context.Context, string) map[int]int { return map[int]int{2: 3} }
	if got := app.trainLine(ctx, "acme/app"); !strings.Contains(got, " #2 goes first: 3 tasks wait for its files.") {
		t.Errorf("holder: %q", got)
	}
	app.train().waiting = func(context.Context, string) map[int]int { return map[int]int{1: 1} }
	if got := app.trainLine(ctx, "acme/app"); strings.Contains(got, "goes first") {
		t.Errorf("the oldest already goes first: %q", got)
	}
	app.train().waiting = func(context.Context, string) map[int]int { return nil }
	if got := app.trainLine(ctx, "acme/app"); strings.Contains(got, "goes first") {
		t.Errorf("no holds: %q", got)
	}
}

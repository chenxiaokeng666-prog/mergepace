package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/route"
)

// #4632: Today's pull request card says how many tasks wait only for that
// pull request's files, and says nothing when none do.
func TestTodayPullCardSaysHowManyTasksItBlocks(t *testing.T) {
	t.Parallel()

	app, _ := boardServer(t)
	render := func(d liveData) string {
		rec := httptest.NewRecorder()
		app.render(rec, "repo", "live", d)
		return rec.Body.String()
	}
	top := overviewStatus(overviewIn{Change: "/r/acme/app/agents#how-much"})
	d := liveData{Repo: "acme/app", Label: "agent-ready", Top: &top, Connect: true}
	d.Over.Pulls = []overviewPull{
		{Number: 7, Title: "Big change", Link: "https://github.com/acme/app/pull/7", State: "Waiting"},
		{Number: 8, Title: "Small change", Link: "https://github.com/acme/app/pull/8", State: "Waiting"},
		{Number: 9, Title: "Other change", Link: "https://github.com/acme/app/pull/9", State: "Waiting"},
	}
	d.PullBlocks = pullBlockCounts([]route.PullBlock{
		{PR: 7, Tasks: []string{"#1", "#2", "#3", "#4", "#5"}},
		{PR: 8, Tasks: []string{"#6"}},
	})
	body := render(d)
	for _, want := range []string{"Blocks 5 tasks", "Blocks 1 task<"} {
		if !strings.Contains(body, want) {
			t.Errorf("card lacks %q:\n%s", want, body)
		}
	}
	if n := strings.Count(body, "Blocks "); n != 2 {
		t.Errorf("%d \"Blocks\" lines, want 2 (PR #9 blocks nothing):\n%s", n, body)
	}
	d.PullBlocks = nil
	if body := render(d); strings.Contains(body, "Blocks ") {
		t.Errorf("a card says it blocks tasks with none waiting:\n%s", body)
	}
}

func TestPullBlockCountsSkipsEmptyBlocks(t *testing.T) {
	t.Parallel()
	if got := pullBlockCounts(nil); got != nil {
		t.Fatalf("no blocks: %v", got)
	}
	got := pullBlockCounts([]route.PullBlock{{PR: 3}, {PR: 4, Tasks: []string{"#1", "#2"}}})
	if len(got) != 1 || got[4] != 2 {
		t.Fatalf("counts: %v", got)
	}
}

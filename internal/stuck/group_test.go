package stuck

import (
	"strings"
	"testing"
	"time"
)

// Tasks that wait for the same issue that isn't a task make one item that
// names every one of them; a different cause makes its own item.
func TestNotTaskItemsGroupByCause(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	f := Facts{Now: now, NotTask: []NotTaskWait{
		{Ref: "#5580", On: []string{"#5577"}, Since: now.Add(-2 * time.Hour)},
		{Ref: "#4129", On: []string{"#5577"}, Since: now.Add(-5 * time.Hour)},
		{Ref: "#9", On: []string{"#8"}, Since: now.Add(-time.Hour)},
		{Ref: "#5586", On: []string{"#5577"}, Since: now.Add(-time.Hour)},
		{Ref: "#5586", On: []string{"#5577"}, Since: now.Add(-time.Hour)}, // twice: counted once
	}}
	got := notTaskItems(f)
	if len(got) != 2 {
		t.Fatalf("items %+v, want one per cause", got)
	}
	g := got[0]
	if g.Kind != WaitingNotTask || g.Ref != "#4129" || !g.Since.Equal(now.Add(-5*time.Hour)) {
		t.Fatalf("item %+v, want the longest waiting task's ref and time", g)
	}
	if want := "#5577 blocks 3 tasks (#4129, #5580, #5586), and isn't a task for agents."; g.Why != want {
		t.Fatalf("why %q, want %q", g.Why, want)
	}
	if g.Fix != "Do #5577, make it a task, or remove it from the After: line." {
		t.Fatalf("fix %q", g.Fix)
	}
	if got[1].Ref != "#9" || got[1].Why != "#9 waits for #8, which isn't a task for agents." {
		t.Fatalf("item %+v, want #9 alone", got[1])
	}
	for _, ref := range []string{"#4129", "#5580", "#5586"} {
		if !strings.Contains(g.Why, ref) {
			t.Fatalf("why %q lost %s", g.Why, ref)
		}
	}
}

// Tasks waiting for several issues group by the whole set.
func TestNotTaskItemsGroupBySet(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	f := Facts{Now: now, NotTask: []NotTaskWait{
		{Ref: "#1", On: []string{"#6", "#5"}, Since: now.Add(-3 * time.Hour)},
		{Ref: "#2", On: []string{"#5", "#6"}, Since: now.Add(-time.Hour)},
		{Ref: "#3", On: []string{"#5"}, Since: now.Add(-time.Hour)},
	}}
	got := notTaskItems(f)
	if len(got) != 2 || !strings.Contains(got[0].Why, "block 2 tasks (#1, #2), and aren't tasks") || got[1].Ref != "#3" {
		t.Fatalf("items %+v", got)
	}
}

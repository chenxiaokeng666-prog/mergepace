package stuck

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

func chainItems(refs ...int) []Item {
	var out []Item
	for i, n := range refs {
		out = append(out, Item{Kind: AbandonedDraft, Ref: "PR #" + strconv.Itoa(n), Since: time.Unix(int64(i), 0), Why: "Draft."})
	}
	return out
}

// A stuck chain of three stacked pull requests shows once, on the first.
func TestGroupChainsShowsOnceOnTheHead(t *testing.T) {
	t.Parallel()
	prs := []PR{{Number: 1153}, {Number: 1159, WaitsFor: []int{1153}}, {Number: 1161, WaitsFor: []int{1159}}}
	got := groupChains(chainItems(1161, 1159, 1153), prs)
	if len(got) != 1 || got[0].Ref != "PR #1153" {
		t.Fatalf("items %+v, want one on #1153", got)
	}
	if !strings.Contains(got[0].Why, "Unblocks 2 more: #1159, #1161.") {
		t.Fatalf("why %q", got[0].Why)
	}
}

// A lone stuck pull request, or one stuck behind a pull request that isn't
// stuck, shows as before.
func TestGroupChainsLeavesOthers(t *testing.T) {
	t.Parallel()
	prs := []PR{{Number: 1}, {Number: 2, WaitsFor: []int{1}}, {Number: 3}}
	got := groupChains(chainItems(2, 3), prs)
	if len(got) != 2 || got[0].Why != "Draft." || got[1].Why != "Draft." {
		t.Fatalf("items %+v", got)
	}
}

// A loop of waits doesn't hang or drop everything.
func TestGroupChainsLoop(t *testing.T) {
	t.Parallel()
	prs := []PR{{Number: 1, WaitsFor: []int{2}}, {Number: 2, WaitsFor: []int{1}}}
	if got := groupChains(chainItems(1, 2), prs); len(got) != 2 {
		t.Fatalf("items %+v, want both kept", got)
	}
}

package dispatch

import (
	"strings"
	"testing"
)

func TestLauncherTierNeverDownward(t *testing.T) {
	cases := []struct {
		counts map[Tier]int
		need   Tier
		want   Tier
		ok     bool
	}{
		{map[Tier]int{TierLight: 1, TierStandard: 1, TierStrong: 1}, TierLight, TierLight, true},
		{map[Tier]int{TierStandard: 1}, TierLight, TierStandard, true},
		{map[Tier]int{TierStrong: 1}, TierLight, TierStrong, true},
		{map[Tier]int{TierLight: 1, TierStandard: 1}, TierStrong, "", false},
		{map[Tier]int{TierLight: 1}, TierStandard, "", false},
		{map[Tier]int{TierStandard: 1, TierStrong: 1}, "", TierStandard, true},
		{nil, TierLight, "", false},
	}
	for _, c := range cases {
		got, ok := launcherTier(c.counts, c.need)
		if got != c.want || ok != c.ok {
			t.Errorf("launcherTier(%v, %q) = %q, %v; want %q, %v", c.counts, c.need, got, ok, c.want, c.ok)
		}
	}
}

func TestParseTier(t *testing.T) {
	for in, want := range map[string]Tier{"light": TierLight, "strong": TierStrong, "standard": TierStandard, "": TierStandard, "huge": TierStandard} {
		if got := ParseTier(in); got != want {
			t.Errorf("ParseTier(%q) = %q, want %q", in, got, want)
		}
	}
}

// A sensitive pull request's review needs a strong reviewer, and never goes
// to a light or standard one.
func TestDecideSensitiveReviewNeedsStrong(t *testing.T) {
	f := base()
	f.WaitingReview = []PRHead{{PR: 9, Head: "abc", Strong: true}}
	f.LauncherTiers = map[Role]map[Tier]int{RoleBuilder: {TierStandard: 1}, RoleReviewer: {TierLight: 1, TierStandard: 1}}
	d := Decide(f)
	if len(d.Starts) != 0 {
		t.Fatalf("sensitive review started on a weaker reviewer: %+v", d.Starts)
	}
	if !strings.Contains(holdText(d.Held), "needs a strong agent") {
		t.Fatalf("held: %v", d.Held)
	}
	f.LauncherTiers[RoleReviewer][TierStrong] = 1
	d = Decide(f)
	if len(d.Starts) != 1 || d.Starts[0].Tier != TierStrong || d.Starts[0].LauncherTier != TierStrong || !strings.Contains(d.Starts[0].Reason, "This is a strong task.") {
		t.Fatalf("starts: %+v", d.Starts)
	}
}

// A light task with no light launcher goes to the nearest stronger one.
func TestDecideLightTaskFallsBackUpward(t *testing.T) {
	f := base()
	f.FreeTask, f.FreeTaskTier = true, TierLight
	f.LauncherTiers = map[Role]map[Tier]int{RoleBuilder: {TierStrong: 1}}
	d := Decide(f)
	if len(d.Starts) != 1 || d.Starts[0].Tier != TierLight || d.Starts[0].LauncherTier != TierStrong {
		t.Fatalf("starts: %+v held: %v", d.Starts, d.Held)
	}
}

// Without tiers set, every launcher counts as standard, as before.
func TestDecideWithoutTiersIsStandard(t *testing.T) {
	f := base()
	f.FreeTask = true
	d := Decide(f)
	if len(d.Starts) != 1 || d.Starts[0].Tier != TierStandard || d.Starts[0].LauncherTier != TierStandard || strings.Contains(d.Starts[0].Reason, "This is a") {
		t.Fatalf("starts: %+v", d.Starts)
	}
	f.FreeTaskTier = TierStrong
	if d := Decide(f); len(d.Starts) != 0 {
		t.Fatalf("strong task started on standard launchers: %+v", d.Starts)
	}
}

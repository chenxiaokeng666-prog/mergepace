package dispatch

import (
	"strings"
	"testing"
	"time"
)

// #6617: after a builder for a review's requested changes ended without a
// fix or an answer, the next start for that review is a strong builder,
// never a reviewer on the same commit; two strong silent ends hold the
// pull request for a person, naming what they said; a builder that pushed
// or commented leaves the rule as it was.
func TestDecideSilentEnds(t *testing.T) {
	t.Parallel()
	builder := func(h time.Duration, tier Tier, silent bool, words string) Start {
		s := Start{Role: RoleBuilder, Rule: RuleChanges, PR: 9, ReviewID: "r1", Task: "#3", At: ago(h), CalledIn: true,
			Ended: true, EndedAt: ago(h - 30*time.Minute), ClaimGranted: true, Tier: tier, LastWords: words}
		if silent {
			s.SilentEnd = s.EndedAt.Add(time.Second)
		}
		return s
	}
	facts := func(starts ...Start) Facts {
		f := base()
		f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: ago(5 * time.Hour), Task: "#3", Writer: true, Tier: TierStandard}}
		f.WaitingReview = []PRHead{{PR: 9, Head: "aaa", ChangesAsked: true, WaitingSince: ago(5 * time.Hour)}}
		f.LauncherTiers = map[Role]map[Tier]int{RoleBuilder: {TierStandard: 1, TierStrong: 1}, RoleReviewer: {TierStandard: 1}}
		f.Starts = append([]Start{{Role: RoleReviewer, Rule: RuleReview, PR: 9, Head: "aaa", At: ago(6 * time.Hour), CalledIn: true, Ended: true}}, starts...)
		return f
	}
	tests := []struct {
		name     string
		f        Facts
		wantTier Tier // of the one builder started; "" when none
		held     []string
	}{
		{
			name:     "one standard builder ended silent: a strong builder next",
			f:        facts(builder(4*time.Hour, TierStandard, true, "I couldn't run the tests.")),
			wantTier: TierStrong,
		},
		{
			name:     "the second builder ended silent: a strong builder, not a reviewer",
			f:        facts(builder(4*time.Hour, TierStandard, false, ""), builder(3*time.Hour, TierStandard, true, "")),
			wantTier: TierStrong,
		},
		{
			name: "two strong builders ended silent: held for a person, naming what they said",
			f: facts(builder(4*time.Hour, TierStandard, true, ""), builder(3*time.Hour, TierStrong, true, "The fix needs a migration."),
				builder(2*time.Hour, TierStrong, true, "")),
			held: []string{"2 strong builders started for #9's requested changes ended without a fix or an answer", `"The fix needs a migration."; no reason given`, "posted on #9"},
		},
		{
			name: "one builder just ended and isn't checked yet: it waits for the check",
			f: func() Facts {
				s := builder(time.Hour, TierStandard, false, "")
				s.EndedAt = ago(10 * time.Second)
				return facts(builder(2*time.Hour, TierStandard, false, ""), s)
			}(),
			held: []string{"Mergepace is checking whether it pushed or answered"},
		},
		{
			name: "Mergepace's own post of the silent end, read as the builder's answer: still a strong builder",
			f: func() Facts {
				s := builder(4*time.Hour, TierStandard, true, "")
				f := facts(s)
				f.ChangesRequested[0].AnsweredAt = s.SilentEnd.Add(2 * time.Second)
				f.WaitingReview[0].AnsweredAt = f.ChangesRequested[0].AnsweredAt
				return f
			}(),
			wantTier: TierStrong,
		},
		{
			name:     "a builder that pushed or commented (not silent): the next builder on the task's tier",
			f:        facts(builder(4*time.Hour, TierStandard, false, "")),
			wantTier: TierStandard,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Decide(tc.f)
			var tiers []Tier
			for _, s := range got.Starts {
				if s.Role != RoleBuilder || s.Rule != RuleChanges || s.PR != 9 {
					t.Fatalf("started %+v: want only a builder for #9's review", s)
				}
				tiers = append(tiers, s.Tier)
			}
			switch {
			case tc.wantTier == "" && len(tiers) > 0:
				t.Fatalf("started builders on %v: want none", tiers)
			case tc.wantTier != "" && (len(tiers) != 1 || tiers[0] != tc.wantTier):
				t.Fatalf("started builders on %v: want one on %s (held %+v)", tiers, tc.wantTier, got.Held)
			}
			all := holdText(got.Held)
			for _, h := range tc.held {
				if !strings.Contains(all, h) {
					t.Errorf("held = %s, want it to contain %q", all, h)
				}
			}
			checkStarts(t, got)
		})
	}
}

// #6617: the review whose builder ended without a fix or an answer is
// never looked at again by a reviewer while it waits for its check; the
// decision wakes when the check's wait is over.
func TestDecideSilentCheckWakes(t *testing.T) {
	t.Parallel()
	f := base()
	f.ChangesRequested = []ChangeRequest{{PR: 9, ReviewID: "r1", ReviewAt: ago(5 * time.Hour), Task: "#3", Writer: true}}
	f.WaitingReview = []PRHead{{PR: 9, Head: "aaa", ChangesAsked: true, WaitingSince: ago(5 * time.Hour)}}
	ended := ago(10 * time.Second)
	f.Starts = []Start{
		{Role: RoleReviewer, Rule: RuleReview, PR: 9, Head: "aaa", At: ago(6 * time.Hour), CalledIn: true, Ended: true},
		{Role: RoleBuilder, Rule: RuleChanges, PR: 9, ReviewID: "r1", Task: "#3", At: ago(4 * time.Hour), CalledIn: true, Ended: true, EndedAt: ago(3 * time.Hour), ClaimGranted: true},
		{Role: RoleBuilder, Rule: RuleChanges, PR: 9, ReviewID: "r1", Task: "#3", At: ago(time.Hour), CalledIn: true, Ended: true, EndedAt: ended, ClaimGranted: true},
	}
	got := Decide(f)
	if len(got.Starts) != 0 {
		t.Fatalf("started %+v: want none while the end is checked", got.Starts)
	}
	if want := ended.Add(SilentCheckWait); got.WakeAt.IsZero() || got.WakeAt.After(want) {
		t.Fatalf("wakes at %v, want by %v", got.WakeAt, want)
	}
	// Past the wait with nothing found: the tries are used up with no push
	// and no answer, so no reviewer looks at the same commit again and the
	// pull request waits for a person (#6659).
	f.Now = ended.Add(SilentCheckWait)
	f.Starts[2].EndedAt = ended
	got = Decide(f)
	if len(got.Starts) != 0 {
		t.Fatalf("after the wait: %+v, want none", got.Starts)
	}
	if all := holdText(got.Held); !strings.Contains(all, "so it waits for a person") {
		t.Fatalf("after the wait: held %s, want the hold for a person", all)
	}
}

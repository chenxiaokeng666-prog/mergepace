package dispatch

import (
	"slices"
	"testing"
	"time"
)

// usageFacts is base() with main broken (so a fixer is wanted) and one free
// task (so new work is wanted when main is green).
func usageFacts(edit func(*Facts)) Facts {
	f := base()
	f.PaceTarget = 3
	f.FreeTask = true
	edit(&f)
	return f
}

func TestDecideUsage(t *testing.T) {
	t.Parallel()
	soon := now.Add(time.Hour)
	later := now.Add(2 * time.Hour)
	est := map[Rule]int64{RuleNewWork: 100, RuleFixMain: 50}
	tests := []struct {
		name      string
		usage     UsageFacts
		red       bool
		wantRules []Rule
		wantCodes []HoldCode
		wake      time.Time
	}{
		{name: "no budgets limit nothing", usage: UsageFacts{Estimate: est}, wantRules: []Rule{RuleNewWork}},
		{name: "fits", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Amount: 1000, Counted: 900, PaceRoom: -1}}}, wantRules: []Rule{RuleNewWork}},
		{name: "never starts what doesn't fit", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Amount: 1000, Counted: 901, PaceRoom: -1, FreesAt: soon}}},
			wantCodes: []HoldCode{HoldUsageBudget}, wake: soon},
		{name: "every matching budget must fit", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{
			{Amount: 1000, Counted: 0, PaceRoom: -1}, {Amount: 150, Counted: 100, PaceRoom: -1, FreesAt: later}}},
			wantCodes: []HoldCode{HoldUsageBudget}, wake: later},
		{name: "a budget for another tier doesn't apply", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Tier: "strong", Amount: 10, PaceRoom: -1}}}, wantRules: []Rule{RuleNewWork}},
		{name: "a budget with an unknown tier applies to all work", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Tier: "bogus", Amount: 10, PaceRoom: -1}}},
			wantCodes: []HoldCode{HoldUsageBudget}},
		{name: "a budget for the work's tier applies", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Tier: "standard", Amount: 10, PaceRoom: -1}}},
			wantCodes: []HoldCode{HoldUsageBudget}},
		{name: "the reserve is kept from new work", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Amount: 1000, Counted: 850, Reserve: 100, PaceRoom: -1}}},
			wantCodes: []HoldCode{HoldUsageBudget}},
		{name: "the reserve is there for finishing work", red: true, usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Amount: 1000, Counted: 850, Reserve: 100, PaceRoom: -1}}},
			wantRules: []Rule{RuleFixMain}},
		{name: "new work must fit the pace", usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Amount: 1000, PaceRoom: 99}}},
			wantCodes: []HoldCode{HoldUsagePace}},
		{name: "pace doesn't hold finishing work", red: true, usage: UsageFacts{Estimate: est, Budgets: []BudgetState{{Amount: 1000, PaceRoom: 10}}},
			wantRules: []Rule{RuleFixMain}},
		{name: "quiet hours hold all, even a fixer", red: true, usage: UsageFacts{Estimate: est, QuietUntil: later},
			wantCodes: []HoldCode{HoldQuietHours}, wake: later},
		{name: "a plan at its limit holds all", usage: UsageFacts{Estimate: est, PlanHeldUntil: soon, QuietUntil: later},
			wantCodes: []HoldCode{HoldQuietHours}, wake: soon},
		{name: "plan limit alone", usage: UsageFacts{Estimate: est, PlanHeldUntil: soon},
			wantCodes: []HoldCode{HoldPlanLimit}, wake: soon},
		{name: "a hold at reset time resumes", usage: UsageFacts{Estimate: est, QuietUntil: now, PlanHeldUntil: now, Budgets: []BudgetState{{Amount: 1000, PaceRoom: -1, FreesAt: now}}},
			wantRules: []Rule{RuleNewWork}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := usageFacts(func(f *Facts) {
				f.Usage = tt.usage
				if tt.red {
					f.MainRed = true
					f.FreeTask = false
					f.Launchers[RoleBuilder] = 1
				}
			})
			got := Decide(f)
			var rules []Rule
			for _, s := range got.Starts {
				rules = append(rules, s.Rule)
			}
			if !slices.Equal(rules, tt.wantRules) {
				t.Fatalf("started %v, want %v (held %+v)", rules, tt.wantRules, got.Held)
			}
			var codes []HoldCode
			for _, h := range got.Held {
				if h.Code != "" && h.Code != HoldMainBroken {
					codes = append(codes, h.Code)
				}
			}
			for _, c := range tt.wantCodes {
				if !slices.Contains(codes, c) {
					t.Errorf("held codes %v lack %s", codes, c)
				}
			}
			if len(tt.wantCodes) == 0 && len(codes) != 0 {
				t.Errorf("unexpected holds %v", codes)
			}
			if !got.WakeAt.Equal(tt.wake) {
				t.Errorf("WakeAt = %v, want %v", got.WakeAt, tt.wake)
			}
		})
	}
}

// Two starts in one decision count each other: with room for one, the
// second is held.
func TestDecideUsageStartsCountEachOther(t *testing.T) {
	t.Parallel()
	f := usageFacts(func(f *Facts) {
		f.MainRed = true
		f.FreeTask = false
		f.Usage = UsageFacts{
			Estimate: map[Rule]int64{RuleFixMain: 60, RuleReview: 60},
			Budgets:  []BudgetState{{Amount: 100, PaceRoom: -1}},
		}
	})
	one := Decide(f)
	if len(one.Starts) != 1 || one.Starts[0].Rule != RuleFixMain {
		t.Fatalf("starts = %+v", one.Starts)
	}
	d := &decider{f: f, usageAdded: make([]int64, 1)}
	rq := StartRequest{Role: RoleReviewer, Rule: RuleReview, Tier: TierStandard}
	if !d.usageFits(rq) {
		t.Fatal("first review should fit")
	}
	d.usageReserve(rq)
	if d.usageFits(rq) {
		t.Fatal("second review fits though the first used the room")
	}
}

package settings

import (
	"slices"
	"strings"
	"testing"
)

func TestQuietHoursAddIsSortedAndNeverFewer(t *testing.T) {
	t.Parallel()
	a := QuietHours{"mon": {9, 3}}
	got := a.Add(QuietHours{"mon": {3, 4}, "tue": {1}})
	if !slices.Equal(got["mon"], []int{3, 4, 9}) || !slices.Equal(got["tue"], []int{1}) {
		t.Errorf("Add = %v", got)
	}
	if !slices.Equal(a["mon"], []int{9, 3}) {
		t.Errorf("Add changed its input: %v", a)
	}
}

func TestRunUsageRequired(t *testing.T) {
	t.Parallel()
	if err := (RunUsage{"builder": 5000}).Required(); err != nil {
		t.Error(err)
	}
	if err := (RunUsage{"reviewer": RunUsageOff}).Required(); err == nil || !strings.Contains(err.Error(), "reviewer") {
		t.Errorf("off must be refused, naming the role: %v", err)
	}
}

func TestBudgetsAtMostFour(t *testing.T) {
	t.Parallel()
	b := Budget{Amount: 5000, Window: WindowRolling, Hours: 1}
	if err := (Budgets{b, b, b, b}).Validate(); err != nil {
		t.Error(err)
	}
	if err := (Budgets{b, b, b, b, b}).Validate(); err == nil {
		t.Error("five budgets must be refused")
	}
}

func TestRollingBudgetCantSpread(t *testing.T) {
	t.Parallel()
	on := true
	b := Budget{Amount: 5000, Window: WindowRolling, Hours: 5, Spread: &on}
	if err := b.Validate(); err == nil || !strings.Contains(err.Error(), "spread") {
		t.Errorf("rolling with spread: %v", err)
	}
	b = Budget{Amount: 5000, Window: WindowFixed, Every: EveryDay, At: "09:00", Spread: &on}
	if err := b.Validate(); err != nil {
		t.Errorf("fixed with spread: %v", err)
	}
}

// A full budget holds unless it says "notify" exactly: an absent value, "hold"
// and a value Mergepace can't read all hold, and a value it can't read is
// refused when saved.
func TestBudgetReachedFailsClosed(t *testing.T) {
	t.Parallel()
	base := Budget{Amount: 5000, Window: WindowRolling, Hours: 5}
	for _, c := range []struct {
		reached string
		notify  bool
		valid   bool
	}{
		{"", false, true},
		{ReachedHold, false, true},
		{ReachedNotify, true, true},
		{"Notify", false, false},
		{"ignore", false, false},
	} {
		b := base
		b.Reached = c.reached
		if got := b.Notifies(); got != c.notify {
			t.Errorf("reached %q: Notifies %v, want %v", c.reached, got, c.notify)
		}
		if err := b.Validate(); (err == nil) != c.valid {
			t.Errorf("reached %q: Validate %v, want valid %v", c.reached, err, c.valid)
		}
	}
}

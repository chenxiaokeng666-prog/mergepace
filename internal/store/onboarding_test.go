package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

func TestOnboardingTimes(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	step := func(repo, detail string, at time.Time) events.Event {
		return events.Event{At: at, Repo: repo, Kind: events.OnboardingStep, Detail: detail}
	}
	list := []events.Event{
		step("acme/app", events.OnboardingCode, now.Add(-3*time.Hour)),
		step("acme/app", events.OnboardingCode, now.Add(-2*time.Hour)), // a repeat: the earliest counts
		step("acme/app", events.OnboardingWork, now.Add(-150*time.Minute)),
		step("acme/app", events.OnboardingTaskTaken, now.Add(-100*time.Minute)),
		step("acme/app", events.OnboardingTaskTaken, now.Add(-90*time.Minute)), // a repeat
		step("acme/app", events.OnboardingFirstMerge, now.Add(-time.Hour)),
		step("acme/web", events.OnboardingCode, now.Add(-time.Hour)),
	}
	if err := db.AddEvents(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	code, taken, merge, err := db.OnboardingTimes(ctx, "Acme/App")
	if err != nil {
		t.Fatal(err)
	}
	if !code.Equal(now.Add(-3*time.Hour)) || !taken.Equal(now.Add(-100*time.Minute)) || !merge.Equal(now.Add(-time.Hour)) {
		t.Fatalf("got code %v, taken %v, first merge %v", code, taken, merge)
	}
	code, taken, merge, err = db.OnboardingTimes(ctx, "acme/web")
	if err != nil || code.IsZero() || !taken.IsZero() || !merge.IsZero() {
		t.Fatalf("acme/web: code %v, first merge %v, err %v", code, merge, err)
	}
	code, taken, merge, err = db.OnboardingTimes(ctx, "acme/none")
	if err != nil || !code.IsZero() || !taken.IsZero() || !merge.IsZero() {
		t.Fatalf("unknown repository: %v %v %v", code, merge, err)
	}
}

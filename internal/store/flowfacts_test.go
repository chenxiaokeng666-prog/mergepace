package store

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/stats"
)

// #6464: flow facts days are kept per repository (any case) and UTC day:
// saved again a day is replaced, every field reads back, other
// repositories and days outside the range aren't read, and a save drops the
// repository's rows past KeepFlowDays.
func TestFlowFactDays(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	day := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	now := day.Add(30 * time.Hour)
	old := stats.FlowDay{Repo: "Acme/App", Date: day.Add(-KeepFlowDays - 48*time.Hour), Deploys: 1}
	if err := db.SaveFlowDays(ctx, "Acme/App", []stats.FlowDay{old}, old.Date); err != nil {
		t.Fatal(err)
	}
	first := stats.FlowDay{Repo: "Acme/App", Date: day, FolderWaits: 1, FolderWaitSeconds: 60, FolderWaitLongest: 60,
		Folders: map[string]int{"internal/web": 1}}
	if err := db.SaveFlowDays(ctx, "Acme/App", []stats.FlowDay{first}, now); err != nil {
		t.Fatal(err)
	}
	want := []stats.FlowDay{
		{Repo: "Acme/App", Date: day, FolderWaits: 3, FolderWaitSeconds: 3600.5, FolderWaitLongest: 3000,
			Folders: map[string]int{"internal/web": 2, "-": 1}, TrainsFormed: 2,
			TrainSkipped: map[string]int{"up_to_date": 4}, Deploys: 5, TestRunsQueued: 7, QueuedSeconds: 700, QueuedLongest: 300},
		{Repo: "Acme/App", Date: day.AddDate(0, 0, 1), Deploys: 1, Folders: map[string]int{}, TrainSkipped: map[string]int{}},
	}
	if err := db.SaveFlowDays(ctx, "Acme/App", want, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveFlowDays(ctx, "acme/other", []stats.FlowDay{{Repo: "acme/other", Date: day, Deploys: 9}}, now); err != nil {
		t.Fatal(err)
	}
	got, err := db.FlowFactDays(ctx, []string{"ACME/app"}, day.AddDate(0, 0, -200), day.AddDate(0, 0, 2))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("read back:\n got %+v\nwant %+v", got, want)
	}
	if got, err := db.FlowFactDays(ctx, []string{"acme/app"}, day.AddDate(0, 0, 1), day.AddDate(0, 0, 2)); err != nil || len(got) != 1 || got[0].Deploys != 1 {
		t.Fatalf("one day: %+v %v", got, err)
	}
	if got, err := db.FlowFactDays(ctx, nil, day, day.AddDate(0, 0, 2)); err != nil || got != nil {
		t.Fatalf("no repositories: %+v %v", got, err)
	}
	if err := db.SaveFlowDays(ctx, " ", nil, now); err == nil {
		t.Fatal("days without a repository were saved")
	}
}

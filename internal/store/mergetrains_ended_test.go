package store

import (
	"context"
	"testing"
	"time"
)

// Ended trains read back with their why, their pull requests and how long
// they ran; running ones and older ones don't (#5872).
func TestEndedMergeTrains(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	stale := t0.Add(-6 * time.Hour)
	pulls := []MergeTrainPull{{PR: 3, Head: "h3"}, {PR: 4, Head: "h4"}}
	run := func(why string, at time.Time) {
		n, ok, err := db.StartMergeTrain(ctx, "acme/app", at, stale)
		if err != nil || !ok {
			t.Fatalf("start: %v %v", ok, err)
		}
		if err := db.SaveMergeTrain(ctx, "acme/app", MergeTrain{Number: n, State: MergeTrainTesting, Pulls: pulls}, at); err != nil {
			t.Fatal(err)
		}
		if err := db.EndMergeTrain(ctx, "acme/app", n, why, at.Add(6*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	run(MergeTrainLanded, t0.Add(-48*time.Hour))
	run("red", t0)
	run(MergeTrainLanded, t0.Add(time.Hour))
	if _, ok, err := db.StartMergeTrain(ctx, "acme/app", t0.Add(3*time.Hour), stale); !ok || err != nil {
		t.Fatal("a running train must not stop the read")
	}
	got, err := db.EndedMergeTrains(ctx, "ACME/app", t0.Add(-24*time.Hour))
	if err != nil || len(got) != 2 {
		t.Fatalf("ended since a day ago: %+v %v", got, err)
	}
	if got[0].Number != 3 || got[0].Why != MergeTrainLanded || got[0].Pulls != 2 || got[0].Ended.Sub(got[0].Started) != 6*time.Minute {
		t.Errorf("newest: %+v", got[0])
	}
	if got[1].Why != "red" {
		t.Errorf("older: %+v", got[1])
	}
	if other, err := db.EndedMergeTrains(ctx, "acme/other", t0.Add(-24*time.Hour)); err != nil || len(other) != 0 {
		t.Errorf("another repository's trains: %+v %v", other, err)
	}
}

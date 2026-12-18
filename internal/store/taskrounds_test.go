package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/testdb"
)

// Review rounds are kept once per review, per repository (any case) and
// task; only those asked after a person handed the task out again count,
// and the label mark lasts until the next reset (#316).
func TestTaskRounds(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	read := func(tasks ...string) map[string]TaskRoundState {
		t.Helper()
		got, err := db.TaskRounds(ctx, "acme/app", tasks)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("#1"); len(got) != 0 {
		t.Fatalf("no rounds yet: %v", got)
	}
	rounds := []TaskRound{
		{Task: "#1", ReviewID: "r1", PR: 10, At: t0},
		{Task: "#1", ReviewID: "r2", PR: 10, At: t0.Add(time.Hour)},
		{Task: "#2", ReviewID: "r3", PR: 11, At: t0},
	}
	if err := db.RecordTaskRounds(ctx, "Acme/App", rounds); err != nil {
		t.Fatal(err)
	}
	// The same review seen again (every dispatcher run sees it) is one round.
	if err := db.RecordTaskRounds(ctx, "acme/app", rounds[:1]); err != nil {
		t.Fatal(err)
	}
	got := read("#1", "#2", "#3")
	if got["#1"].Rounds != 2 || got["#2"].Rounds != 1 || len(got) != 2 {
		t.Fatalf("rounds: %v", got)
	}
	if !got["#1"].Last.Equal(t0.Add(time.Hour)) || got["#1"].Labelled {
		t.Fatalf("#1: %+v", got["#1"])
	}
	if other, err := db.TaskRounds(ctx, "acme/other", []string{"#1"}); err != nil || len(other) != 0 {
		t.Fatalf("another repository's: %v %v", other, err)
	}
	aside, err := db.TasksSetAside(ctx, "acme/app", 2, 10)
	if err != nil || len(aside) != 1 || aside[0].Task != "#1" {
		t.Fatalf("set aside at 2: %v %v", aside, err)
	}
	if a := aside[0]; a.PR != 10 || len(a.ReviewIDs) != 2 || a.ReviewIDs[0] != "r2" || a.ReviewIDs[1] != "r1" {
		t.Fatalf("the newest pull request and the reviews, newest first: %+v", a)
	}

	if err := db.MarkTaskRoundsLabelled(ctx, "acme/app", "#1", t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if !read("#1")["#1"].Labelled {
		t.Fatal("the label mark wasn't kept")
	}
	// Handed out again: the earlier rounds and the label no longer count.
	if err := db.ResetTaskRounds(ctx, "ACME/app", "#1", "octo", t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got := read("#1"); len(got) != 0 {
		t.Fatalf("after the reset: %v", got)
	}
	// The review that still stands, seen again after the reset, keeps
	// when it was asked, so it doesn't count again.
	if err := db.RecordTaskRounds(ctx, "acme/app", rounds[1:2]); err != nil {
		t.Fatal(err)
	}
	if got := read("#1"); len(got) != 0 {
		t.Fatalf("a round from before the reset counted: %v", got)
	}
	if err := db.RecordTaskRounds(ctx, "acme/app", []TaskRound{{Task: "#1", ReviewID: "r4", PR: 12, At: t0.Add(4 * time.Hour)}}); err != nil {
		t.Fatal(err)
	}
	if got := read("#1")["#1"]; got.Rounds != 1 || got.Labelled {
		t.Fatalf("a round after the reset: %+v", got)
	}
	if aside, err := db.TasksSetAside(ctx, "acme/app", 2, 10); err != nil || len(aside) != 0 {
		t.Fatalf("set aside after the reset: %v %v", aside, err)
	}

	// Refused without their parts.
	if err := db.RecordTaskRounds(ctx, "acme/app", []TaskRound{{Task: "#1", At: t0}}); err == nil {
		t.Fatal("a round without a review was saved")
	}
	if err := db.ResetTaskRounds(ctx, "acme/app", "#1", "", t0); err == nil {
		t.Fatal("a reset without who did it was saved")
	}
}

// At most maxTaskRounds rounds are kept per repository, the oldest first
// out.
func TestTaskRoundsCapped(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	list := make([]TaskRound, 0, maxTaskRounds+1)
	for i := range maxTaskRounds + 1 {
		task := "#2"
		if i == 0 {
			task = "#1" // the oldest
		}
		list = append(list, TaskRound{Task: task, ReviewID: "r" + time.Duration(i).String(), At: t0.Add(time.Duration(i) * time.Second)})
	}
	if err := db.RecordTaskRounds(ctx, "acme/app", list); err != nil {
		t.Fatal(err)
	}
	got, err := db.TaskRounds(ctx, "acme/app", []string{"#1", "#2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := got["#1"]; ok || got["#2"].Rounds != maxTaskRounds {
		t.Fatalf("kept: #1 %v, #2 %d", got["#1"], got["#2"].Rounds)
	}
}

// Reviews asking for changes on one unchanged head are one round, and a new
// head after them is the next; rounds saved without a head count one each,
// as before heads were saved (#4701).
func TestTaskRoundsPerHead(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 25, 9, 0, 0, 0, time.UTC)
	read := func(task string) TaskRoundState {
		t.Helper()
		got, err := db.TaskRounds(ctx, "acme/app", []string{task})
		if err != nil {
			t.Fatal(err)
		}
		return got[task]
	}
	record := func(rounds ...TaskRound) {
		t.Helper()
		if err := db.RecordTaskRounds(ctx, "acme/app", rounds); err != nil {
			t.Fatal(err)
		}
	}
	// Three reviews on head a.
	record(
		TaskRound{Task: "#1", ReviewID: "r1", PR: 10, Head: "a", At: t0},
		TaskRound{Task: "#1", ReviewID: "r2", PR: 10, Head: "a", At: t0.Add(time.Minute)},
		TaskRound{Task: "#1", ReviewID: "r3", PR: 10, Head: "a", At: t0.Add(2 * time.Minute)},
	)
	if got := read("#1"); got.Rounds != 1 || len(got.ReviewIDs) != 3 || !got.Last.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("three reviews on one head: %+v", got)
	}
	if aside, err := db.TasksSetAside(ctx, "acme/app", 2, 10); err != nil || len(aside) != 0 {
		t.Fatalf("set aside at 2 after one head: %v %v", aside, err)
	}
	// A new head after them is the next round.
	record(TaskRound{Task: "#1", ReviewID: "r4", PR: 10, Head: "b", At: t0.Add(time.Hour)})
	if got := read("#1"); got.Rounds != 2 {
		t.Fatalf("a new head: %+v", got)
	}
	if aside, err := db.TasksSetAside(ctx, "acme/app", 2, 10); err != nil || len(aside) != 1 || aside[0].Rounds != 2 {
		t.Fatalf("set aside at 2 after two heads: %v %v", aside, err)
	}

	// Rounds saved without a head still count one each, beside those
	// with one.
	record(
		TaskRound{Task: "#2", ReviewID: "o1", PR: 11, At: t0},
		TaskRound{Task: "#2", ReviewID: "o2", PR: 11, At: t0.Add(time.Minute)},
		TaskRound{Task: "#2", ReviewID: "n1", PR: 11, Head: "c", At: t0.Add(time.Hour)},
		TaskRound{Task: "#2", ReviewID: "n2", PR: 11, Head: "c", At: t0.Add(2 * time.Hour)},
	)
	if got := read("#2"); got.Rounds != 3 {
		t.Fatalf("two rounds without a head and one head: %+v", got)
	}
	if aside, err := db.TasksSetAside(ctx, "acme/app", 3, 10); err != nil || len(aside) != 1 || aside[0].Task != "#2" {
		t.Fatalf("set aside at 3: %v %v", aside, err)
	}
}

// Claims given back are kept per repository (any case) and task, read the
// newest first, and ended up to a time (#5114): a new connection (a
// restart, another server copy) reads the same ones.
func TestTaskGiveBacks(t *testing.T) {
	t.Parallel()
	url := testdb.Fresh(t, SchemaKey(), buildTemplate)
	db := openTest(t, url)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 28, 18, 0, 0, 0, time.UTC)
	for _, g := range []struct {
		task string
		at   time.Time
		mark string
		why  string
	}{{"#1", t0, "m", ""}, {"#1", t0.Add(20 * time.Minute), "m", "main's failure, not mine"}, {"#1", t0.Add(20 * time.Minute), "m", "a second save"}, {"#2", t0, "", ""}} {
		if err := db.SaveTaskGiveBack(ctx, "Acme/App", g.task, TaskGiveBack{At: g.at, Mark: g.mark, Why: g.why}); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SaveTaskGiveBack(ctx, "acme/app", "", TaskGiveBack{At: t0}); err == nil {
		t.Fatal("a give-back with no task was saved")
	}
	read := func(db *DB) map[string][]TaskGiveBack {
		t.Helper()
		got, err := db.TaskGiveBacks(ctx, "acme/app", []string{"#1", "#2", "#3"})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	got := read(db)
	if len(got) != 2 || len(got["#1"]) != 2 || len(got["#2"]) != 1 {
		t.Fatalf("give-backs: %+v", got)
	}
	if g := got["#1"]; !g[0].At.Equal(t0.Add(20*time.Minute)) || !g[1].At.Equal(t0) || g[0].Mark != "m" {
		t.Fatalf("#1, the newest first: %+v", g)
	}
	// Each keeps the why it was saved with (#6491): the first save of a
	// moment wins, and one sent with none stays empty.
	if g := got["#1"]; g[0].Why != "main's failure, not mine" || g[1].Why != "" {
		t.Fatalf("#1's whys: %+v", g)
	}
	if other, err := db.TaskGiveBacks(ctx, "acme/other", []string{"#1"}); err != nil || len(other) != 0 {
		t.Fatalf("another repository's: %v %v", other, err)
	}
	// What a restart reads: the same rows from a fresh connection.
	if again := read(openTest(t, url)); len(again["#1"]) != 2 {
		t.Fatalf("after a restart: %+v", again)
	}
	if err := db.EndTaskGiveBacks(ctx, "ACME/app", "#1", t0); err != nil {
		t.Fatal(err)
	}
	if g := read(db)["#1"]; len(g) != 1 || !g[0].At.Equal(t0.Add(20*time.Minute)) {
		t.Fatalf("ended up to t0: %+v", g)
	}
}

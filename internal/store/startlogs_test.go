package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// #6640: a head's log ends are saved once (the first save stands), read
// back under any case of the repository and head, cut to the caps, and
// a head never saved is not found.
func TestStartLogs(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	if _, found, err := db.StartLogs(ctx, "acme/app", "abc"); err != nil || found {
		t.Fatalf("nothing saved: found %v, err %v", found, err)
	}
	many := make([]string, StartLogLines+5)
	for i := range many {
		many[i] = "line"
	}
	many[len(many)-1] = strings.Repeat("x", StartLogLineMax+10)
	logs := []StartLog{{Job: "go-tests (1)", Lines: many}, {Job: "b"}, {Job: "c"}, {Job: "d"}}
	if err := db.SaveStartLogs(ctx, "Acme/App", "ABC", logs, now); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveStartLogs(ctx, "acme/app", "abc", []StartLog{{Job: "later"}}, now); err != nil {
		t.Fatal(err)
	}
	got, found, err := db.StartLogs(ctx, "acme/app", "abc")
	if err != nil || !found {
		t.Fatalf("saved head: found %v, err %v", found, err)
	}
	if len(got) != StartLogJobs || got[0].Job != "go-tests (1)" {
		t.Fatalf("jobs %+v, want the first save cut to %d jobs", got, StartLogJobs)
	}
	if n := len(got[0].Lines); n != StartLogLines {
		t.Fatalf("%d lines kept, want %d", n, StartLogLines)
	}
	if last := got[0].Lines[StartLogLines-1]; len([]rune(last)) != StartLogLineMax {
		t.Fatalf("last line has %d characters, want %d", len([]rune(last)), StartLogLineMax)
	}

	// None found is saved too, and an old row goes when a new one is saved.
	if err := db.SaveStartLogs(ctx, "acme/app", "empty", nil, now); err != nil {
		t.Fatal(err)
	}
	if got, found, err := db.StartLogs(ctx, "acme/app", "empty"); err != nil || !found || len(got) != 0 {
		t.Fatalf("empty save: %v %v %v", got, found, err)
	}
	if err := db.SaveStartLogs(ctx, "acme/app", "new", nil, now.Add(KeepStartLogs+time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, found, _ := db.StartLogs(ctx, "acme/app", "abc"); found {
		t.Fatal("a row older than KeepStartLogs is still kept")
	}
}

package store

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// TaskSeenTimes lists only the repository's task_seen events inside the
// period, oldest first, whatever the repository's case.
func TestTaskSeenTimes(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	at := func(m int) time.Time { return now.Add(time.Duration(m) * time.Minute) }
	if err := db.AddEvents(ctx, []events.Event{
		{At: at(-50), Repo: "acme/app", Kind: events.TaskSeen, Task: "#1"},
		{At: at(-30), Repo: "Acme/App", Kind: events.TaskSeen, Task: "#2"},
		{At: at(-20), Repo: "acme/app", Kind: events.TaskClosed, Task: "#3"}, // another kind
		{At: at(-10), Repo: "acme/other", Kind: events.TaskSeen, Task: "#4"}, // another repository
		{At: at(-5), Repo: "acme/app", Kind: events.TaskSeen, Task: "#5"},
		{At: at(5), Repo: "acme/app", Kind: events.TaskSeen, Task: "#6"}, // after the period
	}, now); err != nil {
		t.Fatal(err)
	}
	got, err := db.TaskSeenTimes(ctx, "acme/app", at(-40), at(0))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got[0].Equal(at(-30)) || !got[1].Equal(at(-5)) {
		t.Fatalf("task_seen times = %v, want %v and %v", got, at(-30), at(-5))
	}
	if none, err := db.TaskSeenTimes(ctx, "acme/none", at(-90), at(0)); err != nil || len(none) != 0 {
		t.Fatalf("other repository = %v, %v; want none", none, err)
	}
}

package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestWhyEvents(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	add := func(at time.Time, repo, kind, task string, pr int, detail string) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, `INSERT INTO events (at, repo, kind, agent, task, pr, detail) VALUES ($1, $2, $3, '', $4, $5, $6)`,
			at, repo, kind, task, pr, detail); err != nil {
			t.Fatal(err)
		}
	}
	add(now.Add(-3*time.Hour), "acme/app", "pr_opened", "#9", 5, "")
	add(now.Add(-2*time.Hour), "Acme/App", "pr_merged", "#9", 5, "")       // other spelling
	add(now.Add(-time.Hour), "acme/app", "pr_reverts", "", 6, "5")         // names pull request 5
	add(now.Add(-time.Hour), "acme/app", "pr_opened", "", 7, "")           // another pull request
	add(now.Add(-time.Hour), "acme/other", "pr_opened", "#9", 5, "")       // another repository
	add(now.Add(-WhyKeep-time.Hour), "acme/app", "pr_opened", "#9", 5, "") // kept too long ago

	pr, err := db.WhyEventsForPR(ctx, "acme/app", 5, now)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range pr {
		got = append(got, fmt.Sprint(e.Kind, " ", e.PR))
	}
	if want := []string{"pr_opened 5", "pr_merged 5", "pr_reverts 6"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("pull request events %q, want %q (oldest first)", got, want)
	}
	task, err := db.WhyEventsForTask(ctx, "acme/app", "#9", now)
	if err != nil || len(task) != 2 {
		t.Fatalf("task events %v, %v; want 2", task, err)
	}
	if none, err := db.WhyEventsForTask(ctx, "acme/app", "#404", now); err != nil || len(none) != 0 {
		t.Fatalf("unknown task: %v, %v", none, err)
	}

	// Past the cap, the newest are kept, still oldest first.
	for i := 0; i < WhyMaxEvents+5; i++ {
		add(now.Add(-time.Duration(WhyMaxEvents+10-i)*time.Minute), "acme/app", "pr_pushed", "", 8, fmt.Sprint(i))
	}
	many, err := db.WhyEventsForPR(ctx, "acme/app", 8, now)
	if err != nil || len(many) != WhyMaxEvents {
		t.Fatalf("%d events, %v; want %d", len(many), err, WhyMaxEvents)
	}
	if many[0].Detail != "5" || many[len(many)-1].Detail != fmt.Sprint(WhyMaxEvents+4) {
		t.Errorf("kept %q … %q, want the newest, oldest first", many[0].Detail, many[len(many)-1].Detail)
	}
}

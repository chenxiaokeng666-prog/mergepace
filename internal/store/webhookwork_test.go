package store

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// #4907: webhook_work keeps one row per repository and key, a newer save
// replacing the one waiting; lists what is due, the one due longest first;
// deletes a run's row only while no newer save replaced it; keeps each
// repository to its most rows, the oldest going first; and drops old rows.
func TestWebhookWork(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)

	if _, ok, err := db.NextWebhookWork(ctx); ok || err != nil {
		t.Fatalf("empty table: next ok %v err %v", ok, err)
	}
	main := WebhookWork{Repo: "Acme/App", Key: "main|acme/app|abc|check|lint", Kind: "main", Facts: json.RawMessage(`{"sha":"abc"}`), Due: now, Added: now}
	if _, err := db.SaveWebhookWork(ctx, main, 10); err != nil {
		t.Fatal(err)
	}
	kick := WebhookWork{Repo: "acme/app", Key: "kick|acme/app", Kind: "kick", Due: now.Add(time.Minute), Added: now}
	if _, err := db.SaveWebhookWork(ctx, kick, 10); err != nil {
		t.Fatal(err)
	}
	if at, ok, err := db.NextWebhookWork(ctx); !ok || err != nil || !at.Equal(now) {
		t.Fatalf("next: %v %v %v, want %v", at, ok, err, now)
	}

	// Only what is due by now; the follow-up waits for its time.
	got, err := db.DueWebhookWork(ctx, now, 10)
	if err != nil || len(got) != 1 || got[0].Repo != "acme/app" || got[0].Kind != "main" || string(got[0].Facts) != `{"sha": "abc"}` || got[0].Version != 1 {
		t.Fatalf("due: %+v %v", got, err)
	}
	if got, _ := db.DueWebhookWork(ctx, now.Add(time.Minute), 10); len(got) != 2 || got[1].Kind != "kick" {
		t.Fatalf("due a minute later: %+v", got)
	}
	if got, _ := db.DueWebhookWork(ctx, now.Add(time.Minute), 1); len(got) != 1 || got[0].Kind != "main" {
		t.Fatalf("capped: %+v", got)
	}

	// A newer save replaces the waiting row: a run of the older one
	// leaves the newer one to run next.
	newer := main
	newer.Facts, newer.Added = json.RawMessage(`{"sha":"abc","conclusion":"failure"}`), now.Add(time.Second)
	if _, err := db.SaveWebhookWork(ctx, newer, 10); err != nil {
		t.Fatal(err)
	}
	if ok, err := db.DoneWebhookWork(ctx, "acme/app", main.Key, 1); ok || err != nil {
		t.Fatalf("done on a replaced row: %v %v", ok, err)
	}
	w, ok, err := db.WebhookWorkOf(ctx, "ACME/app", main.Key)
	if !ok || err != nil || w.Version != 2 || !w.Added.Equal(now.Add(time.Second)) {
		t.Fatalf("after the newer save: %+v %v %v", w, ok, err)
	}
	if ok, err := db.DoneWebhookWork(ctx, "acme/app", main.Key, w.Version); !ok || err != nil {
		t.Fatalf("done: %v %v", ok, err)
	}
	if _, ok, _ := db.WebhookWorkOf(ctx, "acme/app", main.Key); ok {
		t.Fatal("a done row was kept")
	}
	// Version 0: a newer delivery did the work itself.
	if ok, err := db.DoneWebhookWork(ctx, "acme/app", kick.Key, 0); !ok || err != nil {
		t.Fatalf("done whatever its version: %v %v", ok, err)
	}

	// Each repository keeps its most rows, the oldest going first; another
	// repository's rows are left alone.
	other := WebhookWork{Repo: "acme/web", Key: "kick|acme/web", Kind: "kick", Due: now, Added: now.Add(-time.Hour)}
	if _, err := db.SaveWebhookWork(ctx, other, 3); err != nil {
		t.Fatal(err)
	}
	var dropped int64
	for i := range 5 {
		d, err := db.SaveWebhookWork(ctx, WebhookWork{Repo: "acme/app", Key: fmt.Sprintf("outside|%d", i), Kind: "outside", Due: now, Added: now.Add(time.Duration(i) * time.Second)}, 3)
		if err != nil {
			t.Fatal(err)
		}
		dropped += d
	}
	if dropped != 2 {
		t.Errorf("dropped %d rows, want 2", dropped)
	}
	for i, want := range []bool{false, false, true, true, true} {
		if _, ok, _ := db.WebhookWorkOf(ctx, "acme/app", fmt.Sprintf("outside|%d", i)); ok != want {
			t.Errorf("outside|%d kept %v, want %v", i, ok, want)
		}
	}
	if _, ok, _ := db.WebhookWorkOf(ctx, "acme/web", other.Key); !ok {
		t.Error("another repository's row was dropped")
	}

	// Old rows go.
	if n, err := db.DropOldWebhookWork(ctx, now); n != 1 || err != nil {
		t.Fatalf("drop old: %d %v, want 1", n, err)
	}
	if _, ok, _ := db.WebhookWorkOf(ctx, "acme/web", other.Key); ok {
		t.Error("an old row was kept")
	}

	// Rows that can't be saved are refused, never saved half-way.
	for _, bad := range []WebhookWork{
		{Key: "k", Kind: "kick", Due: now, Added: now},
		{Repo: "acme/app", Kind: "kick", Due: now, Added: now},
		{Repo: "acme/app", Key: "k", Due: now, Added: now},
		{Repo: "acme/app", Key: "k", Kind: "kick", Added: now},
		{Repo: "acme/app", Key: "k", Kind: "kick", Due: now, Added: now, Facts: json.RawMessage(`{not json`)},
		{Repo: "acme/app", Key: "k", Kind: "kick", Due: now, Added: now, Facts: json.RawMessage(`"` + string(make([]byte, maxWebhookFacts)) + `"`)},
	} {
		if _, err := db.SaveWebhookWork(ctx, bad, 10); err == nil {
			t.Errorf("saved %+v", bad)
		}
	}
	if _, ok, _ := db.WebhookWorkOf(ctx, "acme/app", "k"); ok {
		t.Error("a refused row was saved")
	}
}

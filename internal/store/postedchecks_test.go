package store

import (
	"context"
	"testing"
	"time"
)

// What a merge rules check last posted is kept per pull request (any case)
// and replaced by the next post; rows nobody posted for postedChecksKeep go
// when a new one is saved (#4008).
func TestPostedChecks(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 23, 9, 0, 0, 0, time.UTC)
	if _, ok, err := db.PostedCheckOf(ctx, "acme/app", 1); err != nil || ok {
		t.Fatalf("nothing saved yet: ok %v, err %v", ok, err)
	}
	old := PostedCheck{Repo: "acme/app", PR: 9, Head: "h0", Sig: "s0", Status: "failure", Posted: t0.Add(-postedChecksKeep - time.Hour)}
	if err := db.SavePostedCheck(ctx, old); err != nil {
		t.Fatal(err)
	}
	c := PostedCheck{Repo: "Acme/App", PR: 1, Head: "h1", Sig: "s1", Status: "in_progress", Settings: "v1", Posted: t0, CISince: t0.Add(-time.Minute)}
	if err := db.SavePostedCheck(ctx, c); err != nil {
		t.Fatal(err)
	}
	got, ok, err := db.PostedCheckOf(ctx, "acme/APP", 1)
	if err != nil || !ok || got.Head != "h1" || got.Sig != "s1" || got.Status != "in_progress" || got.Settings != "v1" || !got.Posted.Equal(t0) || !got.CISince.Equal(c.CISince) {
		t.Fatalf("read back: %+v ok %v err %v", got, ok, err)
	}
	c.Head, c.Sig, c.Status, c.CISince, c.Posted = "h2", "s2", "success", time.Time{}, t0.Add(time.Minute)
	if err := db.SavePostedCheck(ctx, c); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := db.PostedCheckOf(ctx, "acme/app", 1); got.Head != "h2" || got.Status != "success" || !got.CISince.IsZero() {
		t.Fatalf("not replaced: %+v", got)
	}
	if _, ok, _ := db.PostedCheckOf(ctx, "acme/app", 9); ok {
		t.Fatal("an old row was kept")
	}
}

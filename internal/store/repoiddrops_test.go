package store

import (
	"context"
	"testing"
	"time"
)

// #3163: drops are read per code host, from a time and after a seq, in
// order and at most max; old ones are deleted.
func TestRepoIDDrops(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	if err := db.AddRepoIDDrops(ctx, "github.com", []RepoIDDrop{
		{Name: "acme/old", At: t0},
		{ID: "7", At: t0.Add(time.Minute)},
		{Name: "acme/app", ID: "8", At: t0.Add(2 * time.Minute)},
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddRepoIDDrops(ctx, "ghe.example.com", []RepoIDDrop{{ID: "9", At: t0.Add(time.Minute)}}); err != nil {
		t.Fatal(err)
	}
	if err := db.AddRepoIDDrops(ctx, "github.com", nil); err != nil {
		t.Fatal(err)
	}

	got, err := db.RepoIDDropsSince(ctx, "github.com", t0.Add(time.Minute), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != "7" || got[0].Name != "" || got[1].Name != "acme/app" || got[1].ID != "8" || got[0].Seq >= got[1].Seq || !got[1].At.Equal(t0.Add(2*time.Minute)) {
		t.Fatalf("since 12:01 = %+v; want 7 then acme/app 8", got)
	}
	// Paged by seq.
	page, err := db.RepoIDDropsSince(ctx, "github.com", t0, 0, 1)
	if err != nil || len(page) != 1 || page[0].Name != "acme/old" {
		t.Fatalf("first page = %+v, %v; want acme/old", page, err)
	}
	page, err = db.RepoIDDropsSince(ctx, "github.com", t0, page[0].Seq, 5)
	if err != nil || len(page) != 2 || page[0].ID != "7" {
		t.Fatalf("next page = %+v, %v; want 7 and acme/app", page, err)
	}

	if err := db.DeleteRepoIDDropsBefore(ctx, t0.Add(90*time.Second)); err != nil {
		t.Fatal(err)
	}
	if got, err := db.RepoIDDropsSince(ctx, "github.com", t0.Add(-time.Hour), 0, 10); err != nil || len(got) != 1 || got[0].ID != "8" {
		t.Fatalf("github.com after the delete = %+v, %v; want only acme/app", got, err)
	}
	if got, err := db.RepoIDDropsSince(ctx, "ghe.example.com", t0.Add(-time.Hour), 0, 10); err != nil || len(got) != 0 {
		t.Fatalf("ghe.example.com after the delete = %+v, %v; want none", got, err)
	}
}

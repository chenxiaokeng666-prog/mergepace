package store

import (
	"context"
	"fmt"
	"maps"
	"testing"
	"time"
)

// #1907: the server admin page lists the organizations holding a place,
// by name, a page at a time, each with its repositories and the day its
// first was taken on (a freed one keeps it); freed-only and dropped
// organizations are left out. NewOrgsOn counts today's new ones as the
// cap does.
func TestOrgsPage(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	yesterday := now.Add(-24 * time.Hour)
	for _, r := range []struct {
		repo string
		at   time.Time
	}{{"Beta/one", now}, {"beta/two", now}, {"alpha/one", yesterday}, {"gamma/one", now}, {"freed/one", now}, {"gone/one", now}} {
		if _, err := db.TakeOnRepo(ctx, r.repo, r.at, false); err != nil {
			t.Fatal(err)
		}
	}
	// alpha's first repository is freed, and another taken today: alpha
	// keeps yesterday as its first day.
	if err := db.FreeRepo(ctx, "alpha/one", now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.TakeOnRepo(ctx, "alpha/two", now, false); err != nil {
		t.Fatal(err)
	}
	if err := db.FreeRepo(ctx, "freed/one", now); err != nil {
		t.Fatal(err)
	}
	if err := db.DropRepos(ctx, []string{"gone/one"}); err != nil {
		t.Fatal(err)
	}
	page, more, err := db.OrgsPage(ctx, "", 2)
	if err != nil || !more || len(page) != 2 {
		t.Fatalf("first page: %+v %v %v", page, more, err)
	}
	if page[0].Org != "alpha" || page[0].Repos != 1 || !page[0].Added.Equal(yesterday) ||
		page[1].Org != "beta" || page[1].Repos != 2 || !page[1].Added.Equal(now) {
		t.Errorf("first page: %+v", page)
	}
	// freed's repositories were all freed: it is listed with none, so it
	// can still be removed (#2132); gone is dropped.
	page, more, err = db.OrgsPage(ctx, "BETA", 2)
	if err != nil || more || len(page) != 2 || page[0].Org != "freed" || page[0].Repos != 0 || page[1].Org != "gamma" {
		t.Errorf("second page: %+v %v %v", page, more, err)
	}
	// beta, gamma and freed are new today (freed still counts, as for the
	// cap); alpha isn't, and gone is dropped.
	if n, err := db.NewOrgsOn(ctx, now); err != nil || n != 3 {
		t.Errorf("new today: %d %v, want 3", n, err)
	}
	if n, err := db.NewOrgsOn(ctx, yesterday); err != nil || n != 1 {
		t.Errorf("new yesterday: %d %v, want 1", n, err)
	}
}

// #1907: the admin page counts agents holding a claim for its own
// organizations only, each agent once per organization, expired claims
// not at all.
func TestAgentsByOrg(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 14, 15, 0, 0, 0, time.UTC)
	for i, c := range []struct {
		repo, agent, holder string
		expires             time.Time
	}{
		{"acme/app", "octo/builder-a", "1", now.Add(time.Hour)},
		{"Acme/other", "octo/builder-a", "1", now.Add(time.Hour)}, // same agent, same organization
		{"acme/app", "octo/reviewer-b", "1", now.Add(time.Hour)},
		{"acme/app", "octo/builder-c", "1", now.Add(-time.Minute)}, // expired
		{"beta/one", "octo/builder-a", "1", now.Add(time.Hour)},
		{"gamma/one", "octo/builder-d", "2", now.Add(time.Hour)}, // not asked about
		// #2247: a release mark, kept minutes after builder-e gave its
		// claim back, isn't a claim.
		{"beta/one", "octo/builder-e", "1", now.Add(4 * time.Minute)},
	} {
		id := fmt.Sprintf("l%d", i)
		if c.agent == "octo/builder-e" {
			id = "released-" + id
		}
		if _, err := db.pool.Exec(ctx, `INSERT INTO leases (id, repo, agent, task, granted, expires, holder) VALUES ($1, $2, $3, '#1', $4, $5, $6)`,
			id, c.repo, c.agent, now.Add(-time.Hour), c.expires, c.holder); err != nil {
			t.Fatal(err)
		}
	}
	got, err := db.AgentsByOrg(ctx, []string{"ACME", "beta", "empty"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]int{"acme": 2, "beta": 1}; !maps.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got, err := db.AgentsByOrg(ctx, nil, now); err != nil || len(got) != 0 {
		t.Errorf("no organizations: %v %v", got, err)
	}
}

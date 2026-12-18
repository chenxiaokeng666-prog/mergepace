package agents

import (
	"context"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
)

// With the marks full of one organization's sightings, another
// organization's agent seen again within NoteEvery is not written again
// (#3508).
func TestNotedEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	m := &Memory{}
	c := &countStore{Store: m}
	b := Book{Store: c}
	b.noted = listcache.NewLRU[string, time.Time](3, 3, notedOwner)
	t0 := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	if _, err := b.Note(ctx, "acme/app", Sighting{Name: "a"}, t0); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"b", "c", "d", "e"} {
		if _, err := b.Note(ctx, "Big/One", Sighting{Name: n}, t0); err != nil {
			t.Fatal(err)
		}
	}
	before := c.n
	if _, err := b.Note(ctx, "acme/app", Sighting{Name: "a"}, t0.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if c.n != before {
		t.Fatal("another organization's agent was written again after the marks filled")
	}
	if b.noted.Len() != 3 {
		t.Fatalf("len = %d, want 3", b.noted.Len())
	}
}

type countStore struct {
	Store
	n int
}

func (c *countStore) NoteAgent(ctx context.Context, repo string, a Agent) (bool, error) {
	c.n++
	return c.Store.NoteAgent(ctx, repo, a)
}

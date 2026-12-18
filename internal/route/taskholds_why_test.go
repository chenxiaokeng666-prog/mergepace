package route

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// release_claim's why is saved with the give-back (#6491) and read back
// for a task set aside: the newest first, "no reason given" for one sent
// without, never more than the give-backs that set it aside. It never
// changes the count: a why on each still sets the task aside after two,
// and a why alone never does.
func TestGiveBackWhys(t *testing.T) {
	t.Parallel()
	clock := now
	g := &giveBacksFake{}
	r, _ := giveBackRouter(t, g, &clock)
	ctx := context.Background()

	// Given back once with a why: saved, and not set aside yet.
	res := next(t, r, "builder-1")
	r.NoteGiveBackWhy("Acme/App", res.Task.Ref, "  the Paths line misses internal/x.go  ")
	if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	clock = clock.Add(10 * time.Minute)
	r.Invalidate("acme/app")
	if got := g.saved["#40"]; len(got) != 1 || got[0].Why != "the Paths line misses internal/x.go" {
		t.Fatalf("saved: %+v", got)
	}
	if whys, err := r.GiveBackWhys(ctx, "acme/app", []string{"#40"}); err != nil || len(whys) != 0 {
		t.Fatalf("not set aside, so no whys: %v %v", whys, err)
	}
	if res := next(t, r, "builder-x"); res.Task == nil || res.Task.Ref != "#40" {
		t.Fatalf("one give-back with a why still hands it out: %+v", res)
	} else if err := r.Leases.Release(res.Lease.ID); err != nil {
		t.Fatal(err)
	}
	// That give-back had no why: it counts like the first.
	clock = clock.Add(10 * time.Minute)
	r.Invalidate("acme/app")
	if n := g.count("#40"); n != 2 {
		t.Fatalf("%d give-backs, want 2", n)
	}
	whys, err := r.GiveBackWhys(ctx, "acme/app", []string{"#40", "#41", FixMainRef})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{NoReasonGiven, "the Paths line misses internal/x.go"}; !slices.Equal(whys["#40"], want) || len(whys) != 1 {
		t.Fatalf("whys: %v, want #40: %v", whys, want)
	}
	if res := next(t, r, "builder-3"); res.Task == nil || res.Task.Ref != "#41" {
		t.Fatalf("set aside after two: %+v", res)
	}

	// A third, with a why, shows only the newest two.
	g.mu.Lock()
	g.saved["#40"] = append([]GiveBack{{At: clock, Why: "main's failure, not mine"}}, g.saved["#40"]...)
	g.mu.Unlock()
	whys, _ = r.GiveBackWhys(ctx, "acme/app", []string{"#40"})
	if want := []string{"main's failure, not mine", NoReasonGiven}; !slices.Equal(whys["#40"], want) {
		t.Fatalf("newest two: %v", whys["#40"])
	}

	// Unread: an error, never a guess.
	g.mu.Lock()
	g.err = context.DeadlineExceeded
	g.mu.Unlock()
	if _, err := r.GiveBackWhys(ctx, "acme/app", []string{"#40"}); err == nil {
		t.Fatal("unread give-backs answered")
	}
}

// A why is one line of at most MaxGiveBackWhy characters, used once, by
// the next give-back of that task only, and only within a minute; one with
// a fast end isn't saved at all.
func TestGiveBackWhyNote(t *testing.T) {
	t.Parallel()
	clock := now
	g := &giveBacksFake{}
	r, _ := giveBackRouter(t, g, &clock)

	r.NoteGiveBackWhy("acme/app", "#40", strings.Repeat("é", MaxGiveBackWhy+5))
	r.NoteGiveBack("acme/app", "#40", clock)
	if got := g.saved["#40"]; len(got) != 1 || len([]rune(got[0].Why)) != MaxGiveBackWhy {
		t.Fatalf("long why: %+v", got)
	}
	// Used once: the next give-back has none.
	clock = clock.Add(time.Second)
	r.NoteGiveBack("acme/app", "#40", clock)
	if got := g.saved["#40"]; got[0].Why != "" {
		t.Fatalf("why used twice: %+v", got[0])
	}
	// Another task's why isn't this one's; a stale one is dropped.
	r.NoteGiveBackWhy("acme/app", "#41", "for #41")
	r.NoteGiveBackWhy("acme/app", "#42", "too old")
	clock = clock.Add(2 * releaseNoteFor)
	r.NoteGiveBack("acme/app", "#42", clock)
	if got := g.saved["#42"]; len(got) != 1 || got[0].Why != "" {
		t.Fatalf("stale why: %+v", got)
	}
	// A fast end with a why: neither the give-back nor its why is saved.
	r.NoteGiveBackWhy("acme/app", "#43", "agent crashed")
	r.NoteFastEnd("acme/app", "#43")
	r.NoteGiveBack("acme/app", "#43", clock)
	if n := g.count("#43"); n != 0 {
		t.Fatalf("fast end saved %d", n)
	}
}

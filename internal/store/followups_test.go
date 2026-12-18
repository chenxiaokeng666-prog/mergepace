package store

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// Follow-ups are kept one row per item and pull request, in the
// repository's name in lower case, with text cut to FollowUpTextMax (#2403).
func TestAddFollowUps(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	long := strings.Repeat("é", FollowUpTextMax+20)
	added, err := db.AddFollowUps(ctx, "Acme/App", 12, []FollowUp{
		{Text: "internal/web/x.go:42 wrong error", Path: "internal/web/x.go", Line: 42},
		{Text: "  Internal/web/X.go:42   wrong  error "}, // the same item
		{Text: "   "},
		{Text: long},
		{Text: "nul\x00 inside", Path: "a\x00.go", Line: 3}, // PostgreSQL refuses NUL
	}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if len(added) != 3 || added[2].Text != "nul inside" || added[2].Path != "" || added[2].Line != 0 || added[0].Path != "internal/web/x.go" || added[0].Line != 42 || added[0].Repo != "acme/app" || added[0].ID == 0 {
		t.Fatalf("added = %+v", added)
	}
	if got := added[1].Text; got != strings.Repeat("é", FollowUpTextMax) {
		t.Errorf("long text kept as %d characters", len([]rune(got)))
	}
	// Seen again on the same pull request: nothing new. On another pull
	// request: its own row.
	if again, err := db.AddFollowUps(ctx, "acme/app", 12, []FollowUp{{Text: "internal/web/x.go:42 wrong error"}}, t0.Add(time.Minute)); err != nil || len(again) != 0 {
		t.Fatalf("again: %+v, %v", again, err)
	}
	if other, err := db.AddFollowUps(ctx, "acme/app", 13, []FollowUp{{Text: "internal/web/x.go:42 wrong error"}}, t0.Add(time.Minute)); err != nil || len(other) != 1 {
		t.Fatalf("other pull request: %+v, %v", other, err)
	}
	open, err := db.OpenFollowUps(ctx, "ACME/app", 10)
	if err != nil || len(open) != 4 || open[0].PR != 12 || open[3].PR != 13 || !open[0].Created.Equal(t0) {
		t.Fatalf("open = %+v, %v", open, err)
	}
	if c, err := db.FollowUpCounts(ctx, "acme/app"); err != nil || c.Open != 4 || c.Dropped != 0 {
		t.Fatalf("counts = %+v, %v", c, err)
	}
	if c, err := db.FollowUpCounts(ctx, "acme/other"); err != nil || c.Open != 0 {
		t.Fatalf("another repository's counts = %+v, %v", c, err)
	}
}

// FollowUpPulls lists each pull request with open follow-ups once, the
// one waiting longest first, and leaves out handled ones and other
// repositories' (#2497).
func TestFollowUpPulls(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	add := func(repo string, pr int, at time.Time, texts ...string) []FollowUp {
		t.Helper()
		var items []FollowUp
		for _, s := range texts {
			items = append(items, FollowUp{Text: s})
		}
		added, err := db.AddFollowUps(ctx, repo, pr, items, at)
		if err != nil || len(added) != len(texts) {
			t.Fatalf("added = %+v, %v", added, err)
		}
		return added
	}
	add("acme/app", 30, t0.Add(time.Hour), "a", "b")
	add("acme/app", 20, t0, "c")
	done := add("acme/app", 10, t0.Add(-time.Hour), "d")
	add("acme/app", 20, t0.Add(2*time.Hour), "e")
	add("acme/web", 5, t0.Add(-2*time.Hour), "f")
	if ok, err := db.HandleFollowUp(ctx, "acme/app", done[0].ID, FollowUpFiled, t0); err != nil || !ok {
		t.Fatalf("file: %v, %v", ok, err)
	}
	if got, err := db.FollowUpPulls(ctx, "Acme/App", 10); err != nil || fmt.Sprint(got) != "[20 30]" {
		t.Fatalf("pulls = %v, %v; want [20 30]", got, err)
	}
	if got, err := db.FollowUpPulls(ctx, "acme/app", 1); err != nil || fmt.Sprint(got) != "[20]" {
		t.Fatalf("pulls with limit 1 = %v, %v; want [20]", got, err)
	}
	if got, err := db.FollowUpPulls(ctx, "acme/app", 0); err != nil || len(got) != 0 {
		t.Fatalf("pulls with limit 0 = %v, %v", got, err)
	}
}

// Past FollowUpsOpenMax open rows the oldest go and are counted; handled
// rows don't count against the cap (#2403).
func TestFollowUpsCap(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	batch := func(from, n int) []FollowUp {
		var out []FollowUp
		for i := from; i < from+n; i++ {
			out = append(out, FollowUp{Text: fmt.Sprintf("item %d", i)})
		}
		return out
	}
	// FollowUpsOpenMax rows, FollowUpsAddMax at a time, one minute apart.
	for i := 0; i < FollowUpsOpenMax; i += FollowUpsAddMax {
		if _, err := db.AddFollowUps(ctx, "acme/app", 1, batch(i, FollowUpsAddMax), t0.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatal(err)
		}
	}
	// One handled: it no longer counts.
	first, err := db.OpenFollowUps(ctx, "acme/app", 1)
	if err != nil || len(first) != 1 || first[0].Text != "item 0" {
		t.Fatalf("oldest = %+v, %v", first, err)
	}
	if ok, err := db.HandleFollowUp(ctx, "acme/app", first[0].ID, FollowUpFiled, t0.Add(time.Hour)); err != nil || !ok {
		t.Fatalf("handle: %v, %v", ok, err)
	}
	// Three more: two of the oldest open ones go.
	added, err := db.AddFollowUps(ctx, "acme/app", 2, batch(5000, 3), t0.Add(24*time.Hour))
	if err != nil || len(added) != 3 {
		t.Fatalf("added = %+v, %v", added, err)
	}
	c, err := db.FollowUpCounts(ctx, "acme/app")
	if err != nil || c.Open != FollowUpsOpenMax || c.Dropped != 2 {
		t.Fatalf("counts = %+v, %v", c, err)
	}
	oldest, err := db.OpenFollowUps(ctx, "acme/app", 1)
	if err != nil || oldest[0].Text != "item 3" {
		t.Fatalf("oldest now = %+v, %v", oldest, err)
	}
	// The handled one stays, so it isn't added again.
	if again, err := db.AddFollowUps(ctx, "acme/app", 1, []FollowUp{{Text: "item 0"}}, t0.Add(25*time.Hour)); err != nil || len(again) != 0 {
		t.Fatalf("handled item added again: %+v, %v", again, err)
	}
	// A dropped item sent again (e.g. after a restart) isn't added again,
	// counted again or pushes out another row.
	if again, err := db.AddFollowUps(ctx, "acme/app", 1, []FollowUp{{Text: "item 1"}, {Text: "item 2"}}, t0.Add(26*time.Hour)); err != nil || len(again) != 0 {
		t.Fatalf("dropped item added again: %+v, %v", again, err)
	}
	if c, err := db.FollowUpCounts(ctx, "acme/app"); err != nil || c.Open != FollowUpsOpenMax || c.Dropped != 2 {
		t.Fatalf("counts after re-send = %+v, %v", c, err)
	}
	// Dropped rows go FollowUpKeepHandled later, like handled ones.
	db.cleanFollowUps(ctx, t0.Add(24*time.Hour+FollowUpKeepHandled+time.Minute))
	if again, err := db.AddFollowUps(ctx, "acme/app", 1, []FollowUp{{Text: "item 1"}}, t0.Add(24*time.Hour+FollowUpKeepHandled+2*time.Minute)); err != nil || len(again) != 1 {
		t.Fatalf("after clean-up: %+v, %v", again, err)
	}
}

// Handled follow-ups are kept FollowUpKeepHandled, then cleaned; only filed
// or skipped is a handled state, and only an open row of the repository is
// marked (#2403).
func TestHandleFollowUp(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	added, err := db.AddFollowUps(ctx, "acme/app", 1, []FollowUp{{Text: "a"}, {Text: "b"}}, t0)
	if err != nil || len(added) != 2 {
		t.Fatalf("added = %+v, %v", added, err)
	}
	if _, err := db.HandleFollowUp(ctx, "acme/app", added[0].ID, FollowUpOpen, t0); err != ErrFollowUpState {
		t.Fatalf("open as a handled state: %v", err)
	}
	if ok, err := db.HandleFollowUp(ctx, "acme/other", added[0].ID, FollowUpSkipped, t0); err != nil || ok {
		t.Fatalf("another repository's row marked: %v, %v", ok, err)
	}
	if ok, err := db.HandleFollowUp(ctx, "acme/app", added[0].ID, FollowUpSkipped, t0); err != nil || !ok {
		t.Fatalf("skip: %v, %v", ok, err)
	}
	if ok, err := db.HandleFollowUp(ctx, "acme/app", added[0].ID, FollowUpFiled, t0); err != nil || ok {
		t.Fatalf("handled twice: %v, %v", ok, err)
	}
	count := func() int {
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM follow_ups`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	db.cleanFollowUps(ctx, t0.Add(FollowUpKeepHandled-time.Second))
	if n := count(); n != 2 {
		t.Fatalf("rows before 90 days: %d, want 2", n)
	}
	db.cleanFollowUps(ctx, t0.Add(FollowUpKeepHandled+time.Second))
	if n := count(); n != 1 {
		t.Fatalf("rows after 90 days: %d, want 1 (the open one stays)", n)
	}
	// Handling and adding clean up too, without being asked.
	t1 := t0.Add(FollowUpKeepHandled + time.Hour)
	if ok, err := db.HandleFollowUp(ctx, "acme/app", added[1].ID, FollowUpFiled, t0); err != nil || !ok {
		t.Fatalf("file: %v, %v", ok, err)
	}
	if ok, err := db.HandleFollowUp(ctx, "acme/app", added[1].ID, FollowUpFiled, t1); err != nil || ok {
		t.Fatalf("filed twice: %v, %v", ok, err)
	}
	if n := count(); n != 0 {
		t.Fatalf("rows after handling 90 days later: %d, want 0", n)
	}
	more, err := db.AddFollowUps(ctx, "acme/app", 2, []FollowUp{{Text: "c"}}, t0)
	if err != nil || len(more) != 1 {
		t.Fatalf("added = %+v, %v", more, err)
	}
	if ok, err := db.HandleFollowUp(ctx, "acme/app", more[0].ID, FollowUpSkipped, t0); err != nil || !ok {
		t.Fatalf("skip: %v, %v", ok, err)
	}
	if _, err := db.AddFollowUps(ctx, "acme/web", 3, []FollowUp{{Text: "d"}}, t1); err != nil {
		t.Fatal(err)
	}
	if n := count(); n != 1 {
		t.Fatalf("rows after adding 90 days later: %d, want 1 (the new one)", n)
	}
}

// Adds at the same moment on one repository never leave more than
// FollowUpsOpenMax open rows.
func TestFollowUpsCapUnderConcurrentAdds(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC)
	batch := func(prefix string, n int) []FollowUp {
		var out []FollowUp
		for i := range n {
			out = append(out, FollowUp{Text: fmt.Sprintf("%s %d", prefix, i)})
		}
		return out
	}
	for i := 0; i < FollowUpsOpenMax; i += FollowUpsAddMax {
		if _, err := db.AddFollowUps(ctx, "acme/app", 1, batch(fmt.Sprintf("old%d-", i), FollowUpsAddMax), t0); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := db.AddFollowUps(ctx, "acme/app", 2+i, batch(fmt.Sprintf("new%d-", i), 20), t0.Add(time.Minute)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	c, err := db.FollowUpCounts(ctx, "acme/app")
	if err != nil || c.Open != FollowUpsOpenMax {
		t.Fatalf("counts = %+v, %v; want %d open", c, err, FollowUpsOpenMax)
	}
}

package store

import (
	"context"
	"slices"
	"testing"
	"time"
)

// A pending hand-off is kept per repository and task (any case), read by
// any copy (so a restart sees it), replaced by a later one of the same
// task, ended only when saved at or before the end, and bounded by age and
// count on each save (#6256).
func TestHandoffs(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	keep := 24 * time.Hour
	read := func(repo string, most int) []PendingHandoff {
		t.Helper()
		got, err := db.PendingHandoffs(ctx, repo, most)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := read("acme/app", 10); len(got) != 0 {
		t.Fatalf("hand-offs before any save: %v", got)
	}
	for _, bad := range []PendingHandoff{
		{Task: "#1", Branch: "b", SavedAt: t0},
		{Repo: "acme/app", Branch: "b", SavedAt: t0},
		{Repo: "acme/app", Task: "#1", SavedAt: t0},
		{Repo: "acme/app", Task: "#1", Branch: "b"},
	} {
		if err := db.SavePendingHandoff(ctx, bad, keep, 10); err == nil {
			t.Fatalf("saved a hand-off with %+v", bad)
		}
	}
	first := PendingHandoff{Repo: "Acme/App", Task: "#31", Branch: "feat/31-login", Why: "rate limited", Agent: "octo/b-1",
		Paths: []string{"web/login.go", "docs/**"}, SavedAt: t0}
	if err := db.SavePendingHandoff(ctx, first, keep, 10); err != nil {
		t.Fatal(err)
	}
	if err := db.SavePendingHandoff(ctx, PendingHandoff{Repo: "acme/app", Task: "LIN-4", Branch: "LIN-4", SavedAt: t0.Add(time.Minute)}, keep, 10); err != nil {
		t.Fatal(err)
	}
	got := read("ACME/app", 10)
	if len(got) != 2 || got[0].Task != "lin-4" || got[0].Branch != "LIN-4" || len(got[0].Paths) != 0 ||
		got[1].Repo != "acme/app" || got[1].Task != "#31" || got[1].Branch != "feat/31-login" || got[1].Why != "rate limited" ||
		got[1].Agent != "octo/b-1" || !slices.Equal(got[1].Paths, first.Paths) || !got[1].SavedAt.Equal(t0) {
		t.Fatalf("read %+v", got)
	}
	if got := read("acme/other", 10); len(got) != 0 {
		t.Fatalf("another repository's hand-offs were read: %v", got)
	}
	if got := read("acme/app", 1); len(got) != 1 || got[0].Task != "lin-4" {
		t.Fatalf("most not followed: %v", got)
	}
	// A later hand-off of the same task replaces it: one row.
	again := first
	again.Branch, again.SavedAt = "feat/31-login-2", t0.Add(2*time.Minute)
	if err := db.SavePendingHandoff(ctx, again, keep, 10); err != nil {
		t.Fatal(err)
	}
	got = read("acme/app", 10)
	if len(got) != 2 || got[0].Task != "#31" || got[0].Branch != "feat/31-login-2" {
		t.Fatalf("after a second hand-off: %+v", got)
	}
	// An end seen before the newer save keeps it; one after ends it, for
	// that task only.
	if err := db.EndPendingHandoff(ctx, "acme/app", "#31", t0.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 2 {
		t.Fatalf("a hand-off saved after the end was ended: %v", got)
	}
	if err := db.EndPendingHandoff(ctx, "ACME/app", "#31", t0.Add(3*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 1 || got[0].Task != "lin-4" {
		t.Fatalf("after the end: %v", got)
	}
	// A save deletes rows older than keep, and past most the oldest.
	if err := db.SavePendingHandoff(ctx, PendingHandoff{Repo: "acme/app", Task: "#40", Branch: "b40", SavedAt: t0.Add(keep + time.Minute)}, keep, 10); err != nil {
		t.Fatal(err)
	}
	if got := read("acme/app", 10); len(got) != 1 || got[0].Task != "#40" {
		t.Fatalf("an old hand-off was kept: %v", got)
	}
	for i, task := range []string{"#41", "#42"} {
		if err := db.SavePendingHandoff(ctx, PendingHandoff{Repo: "acme/app", Task: task, Branch: "b", SavedAt: t0.Add(keep + time.Duration(2+i)*time.Minute)}, keep, 2); err != nil {
			t.Fatal(err)
		}
	}
	if got := read("acme/app", 10); len(got) != 2 || got[0].Task != "#42" || got[1].Task != "#41" {
		t.Fatalf("most not kept on save: %v", got)
	}
}

// Tries at opening a hand-off's pull request (#6283) are saved with it, so
// a restart or another copy reads them: one try at a time across copies,
// none sooner than the backstop without an event since the last, at most
// most in all, and a later hand-off of the task starts from none.
func TestHandoffTries(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	h := PendingHandoff{Repo: "acme/app", Task: "#40", Branch: "feat/40-x", SavedAt: t0}
	if err := db.SavePendingHandoff(ctx, h, 24*time.Hour, 10); err != nil {
		t.Fatal(err)
	}
	take := func(branch string, try HandoffTry) bool {
		t.Helper()
		ok, err := db.TakeHandoffTry(ctx, "Acme/App", "#40", branch, try)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	saved := func() PendingHandoff {
		t.Helper()
		got, err := db.PendingHandoffs(ctx, "acme/app", 10)
		if err != nil || len(got) != 1 {
			t.Fatalf("read %v, %v", got, err)
		}
		return got[0]
	}
	at := func(min int) time.Time { return t0.Add(time.Duration(min) * time.Minute) }
	plain := func(now int) HandoffTry {
		return HandoffTry{Now: at(now), Most: 3, Backstop: at(now - 10), Burst: at(now - 1)}
	}
	if take("feat/40-other", plain(0)) {
		t.Fatal("a try was taken for a branch that isn't the saved one")
	}
	if _, err := db.TakeHandoffTry(ctx, "acme/app", "#40", h.Branch, HandoffTry{Most: 3}); err == nil {
		t.Fatal("a try without a time was taken")
	}
	if !take(h.Branch, plain(0)) {
		t.Fatal("the first try wasn't taken")
	}
	if take(h.Branch, plain(0)) {
		t.Fatal("a second copy took the same try")
	}
	if err := db.NoteHandoffError(ctx, "acme/app", "#40", h.Branch, "the code host answered 422"); err != nil {
		t.Fatal(err)
	}
	if got := saved(); got.Tries != 1 || !got.TriedAt.Equal(at(0)) || got.LastError != "the code host answered 422" {
		t.Fatalf("saved try %+v", got)
	}
	// No event since: not before the backstop.
	if take(h.Branch, plain(9)) {
		t.Fatal("tried again before the backstop with no event")
	}
	// An event since the last try: once a minute has passed.
	ev := plain(1)
	ev.Event = at(1)
	if take(h.Branch, HandoffTry{Now: at(0), Most: 3, Backstop: at(-10), Event: at(0), Burst: at(-1)}) {
		t.Fatal("an event in the same minute made a second try")
	}
	if !take(h.Branch, ev) {
		t.Fatal("an event since the last try didn't make a try")
	}
	// The event was before that try: it doesn't count again.
	if take(h.Branch, plain(5)) || take(h.Branch, HandoffTry{Now: at(5), Most: 3, Backstop: at(-5), Event: at(1), Burst: at(4)}) {
		t.Fatal("an event before the last try made another")
	}
	if !take(h.Branch, plain(11)) {
		t.Fatal("the backstop didn't make a try")
	}
	if take(h.Branch, plain(30)) {
		t.Fatal("tried more than most times")
	}
	if got := saved(); got.Tries != 3 {
		t.Fatalf("tries %d, want 3", got.Tries)
	}
	// A later hand-off of the task starts again.
	h.Branch, h.SavedAt = "feat/40-x-2", at(40)
	if err := db.SavePendingHandoff(ctx, h, 24*time.Hour, 10); err != nil {
		t.Fatal(err)
	}
	if got := saved(); got.Tries != 0 || !got.TriedAt.IsZero() || got.LastError != "" {
		t.Fatalf("a new hand-off kept the old tries: %+v", got)
	}
	if !take(h.Branch, plain(41)) {
		t.Fatal("a new hand-off's first try wasn't taken")
	}
}

package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// #3377: the writes are kept per account (lower case), read oldest first
// and filtered by count; rows past the hour go as writes come, and both
// caps hold.
func TestAccountWrites(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	note := func(login string, at time.Time, maxAccounts, maxWrites int) {
		t.Helper()
		if err := db.NoteAccountWrite(ctx, login, at, maxAccounts, maxWrites); err != nil {
			t.Fatal(err)
		}
	}
	count := func() int {
		t.Helper()
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM account_writes`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}

	// Out of order and in any case: read in order, under the lower-case
	// login.
	note("Bot", t0.Add(2*time.Second), 10, 10)
	note("bot", t0, 10, 10)
	note("BOT", t0.Add(time.Second), 10, 10)
	note("other", t0, 10, 10)
	note(" ", t0, 10, 10)
	got, err := db.AccountWritesSince(ctx, []string{"BoT"}, t0.Add(-time.Minute), 0)
	if err != nil {
		t.Fatal(err)
	}
	if w := got["bot"]; len(got) != 1 || len(w) != 3 || !w[0].Equal(t0) || !w[2].Equal(t0.Add(2*time.Second)) {
		t.Fatalf("bot's writes = %v", got)
	}
	// Every account with at least least writes after since.
	if got, err := db.AccountWritesSince(ctx, nil, t0.Add(-time.Minute), 2); err != nil || len(got) != 1 || len(got["bot"]) != 3 {
		t.Fatalf("accounts with 2 writes = %v, %v", got, err)
	}
	if got, err := db.AccountWritesSince(ctx, nil, t0, 1); err != nil || len(got) != 1 || len(got["bot"]) != 2 {
		t.Fatalf("writes after t0 = %v, %v", got, err)
	}

	// The newest maxWrites of an account are kept.
	for i := 0; i < 5; i++ {
		note("bot", t0.Add(time.Duration(10+i)*time.Second), 10, 4)
	}
	got, _ = db.AccountWritesSince(ctx, []string{"bot"}, t0.Add(-time.Minute), 0)
	if w := got["bot"]; len(w) != 4 || !w[0].Equal(t0.Add(11*time.Second)) {
		t.Fatalf("after the cap: %v", w)
	}

	// Rows not after an hour before a new write are deleted.
	note("late", t0.Add(time.Hour+13*time.Second), 10, 4)
	if n := count(); n != 2 {
		t.Fatalf("%d rows after the hour, want 2 (bot's newest and late's)", n)
	}

	// At most maxAccounts accounts: those whose newest write is oldest go.
	for i := 0; i < 4; i++ {
		note(fmt.Sprintf("u%d", i), t0.Add(time.Hour+time.Duration(20+i)*time.Second), 3, 4)
	}
	got, _ = db.AccountWritesSince(ctx, nil, t0, 1)
	if len(got) != 3 || got["u3"] == nil || got["u2"] == nil || got["u1"] == nil {
		t.Fatalf("accounts kept: %v", got)
	}
}

// #3403: two server copies noting writes for the same accounts at once
// neither deadlock nor overshoot the caps: every note succeeds, every
// write is counted, and the caps hold once both are done.
func TestAccountWritesConcurrent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	t0 := time.Date(2026, 11, 21, 9, 0, 0, 0, time.UTC)
	logins := []string{"a", "b", "c"}
	const copies, notes = 2, 60
	// run notes notes from each copy at once, logins in turn, at distinct
	// times within the hour.
	run := func(db *DB, maxAccounts, maxWrites int) {
		t.Helper()
		start := make(chan struct{})
		errs := make(chan error, copies)
		for c := 0; c < copies; c++ {
			go func() {
				<-start
				for i := 0; i < notes; i++ {
					// The copies go through the logins in opposite orders.
					login := logins[i%len(logins)]
					if c == 1 {
						login = logins[len(logins)-1-i%len(logins)]
					}
					at := t0.Add(time.Duration(i*copies+c) * time.Second)
					if err := db.NoteAccountWrite(ctx, login, at, maxAccounts, maxWrites); err != nil {
						errs <- fmt.Errorf("copy %d, note %d: %w", c, i, err)
						return
					}
				}
				errs <- nil
			}()
		}
		close(start)
		for c := 0; c < copies; c++ {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
	}

	// Caps above the writes: each account has every write noted for it.
	db := testDB(t)
	run(db, 10, 1000)
	got, err := db.AccountWritesSince(ctx, nil, t0.Add(-time.Minute), 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range logins {
		if n := len(got[l]); n != copies*notes/len(logins) {
			t.Fatalf("%s has %d writes, want %d (all: %v)", l, n, copies*notes/len(logins), got)
		}
	}

	// Caps below them: both hold.
	db = testDB(t)
	run(db, 2, 5)
	got, err = db.AccountWritesSince(ctx, nil, t0.Add(-time.Minute), 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) == 0 || len(got) > 2 {
		t.Fatalf("%d accounts kept, want 1 or 2: %v", len(got), got)
	}
	for l, w := range got {
		if len(w) > 5 {
			t.Fatalf("%s has %d writes, want at most 5", l, len(w))
		}
	}
}

package store

import (
	"context"
	"testing"
	"time"
)

// #4917: each copy's hours are upserted as absolute numbers, so a repeated
// write doesn't count twice; the share adds every copy up (one that
// stopped included) from the hour asked on; rows past 8 days go, and each
// UTC day's line is claimed once.
func TestInFlightSaveSumAndLog(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	hour := time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)
	now := hour.Add(30 * time.Minute)
	save := func(copy string, at time.Time, h ...InFlightHour) {
		t.Helper()
		if err := db.SaveInFlight(ctx, copy, h, at); err != nil {
			t.Fatal(err)
		}
	}
	sum := func(since time.Time) (time.Duration, time.Duration) {
		t.Helper()
		b, u, err := db.InFlightSince(ctx, since)
		if err != nil {
			t.Fatal(err)
		}
		return b, u
	}

	save("a", now, InFlightHour{Hour: hour, Busy: 5 * time.Minute, Up: 20 * time.Minute})
	save("a", now, InFlightHour{Hour: hour, Busy: 5 * time.Minute, Up: 20 * time.Minute}) // a retry: replaces
	save("a", now, InFlightHour{Hour: hour, Busy: 6 * time.Minute, Up: 30 * time.Minute})
	save("b", now, InFlightHour{Hour: hour, Busy: 3 * time.Minute, Up: 30 * time.Minute},
		InFlightHour{Hour: hour.Add(-time.Hour), Busy: 10 * time.Minute, Up: time.Hour})

	if b, u := sum(hour.Add(-time.Hour)); b != 19*time.Minute || u != 2*time.Hour {
		t.Fatalf("since the hour before: busy %v up %v; want 19m and 2h", b, u)
	}
	// Since part-way through the hour: the whole hour counts.
	if b, u := sum(hour.Add(10 * time.Minute)); b != 9*time.Minute || u != time.Hour {
		t.Fatalf("since this hour: busy %v up %v; want 9m and 1h", b, u)
	}

	// Rows past 8 days go at the next save; a save with no hours still cleans.
	save("c", now.Add(-KeepInFlight-2*time.Hour), InFlightHour{Hour: hour.Add(-KeepInFlight - 2*time.Hour), Busy: time.Hour, Up: time.Hour})
	if b, _ := sum(hour.Add(-KeepInFlight - 3*time.Hour)); b != 79*time.Minute {
		t.Fatalf("before the cleanup: busy %v; want 1h19m", b)
	}
	save("a", now)
	if b, _ := sum(hour.Add(-KeepInFlight - 3*time.Hour)); b != 19*time.Minute {
		t.Fatalf("after the cleanup: busy %v; want 19m", b)
	}

	// One line a day, whoever asks.
	claim := func(at time.Time) bool {
		t.Helper()
		ok, err := db.ClaimInFlightLog(ctx, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !claim(now) {
		t.Fatal("the first claim of the day was refused")
	}
	if claim(now.Add(5 * time.Hour)) {
		t.Fatal("a second claim on the same UTC day was granted")
	}
	if !claim(now.Add(12 * time.Hour)) {
		t.Fatal("the next UTC day's claim was refused")
	}
	// Days older than KeepInFlight are dropped with the rows, so the table
	// stays small; a day that old is never asked for again.
	if !claim(now.Add(-KeepInFlight - 24*time.Hour)) {
		t.Fatal("an old day's first claim was refused")
	}
	save("a", now)
	if !claim(now.Add(-KeepInFlight - 24*time.Hour)) {
		t.Fatal("an old day was not dropped")
	}
}

package github

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

func TestAccountWritesHoldsAtEightyPercent(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	perMin := int(WriteHoldShare * SecondaryPerMinute)
	var a AccountWrites
	for i := 0; i < perMin-1; i++ {
		a.Note("Agent-Bob", now.Add(time.Duration(i)*100*time.Millisecond))
	}
	at := now.Add(30 * time.Second)
	if _, held := a.HeldUntil("agent-bob", at); held {
		t.Fatalf("held under %d writes a minute", perMin)
	}
	a.Note("agent-bob", now.Add(20*time.Second))
	until, held := a.HeldUntil("AGENT-BOB", at)
	if !held {
		t.Fatalf("not held at %d writes a minute", perMin)
	}
	if want := now.Add(time.Minute); !until.Equal(want) {
		t.Errorf("until = %v, want %v (the oldest write leaving the minute)", until, want)
	}
	if _, held := a.HeldUntil("someone-else", at); held {
		t.Error("another account is held")
	}
	if _, held := a.HeldUntil("agent-bob", until); held {
		t.Error("still held once the oldest write left the minute")
	}
	if got := a.Held(at); len(got) != 1 || !got["agent-bob"].Equal(until) {
		t.Errorf("Held = %v, want only agent-bob until %v", got, until)
	}
	if got := a.Held(until); got != nil {
		t.Errorf("Held after the hold = %v, want nil", got)
	}
}

func TestAccountWritesHourlyHold(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	perHour := int(WriteHoldShare * SecondaryPerHour)
	var a AccountWrites
	// Spread so no minute reaches its own threshold; noted newest first
	// to check out-of-order deliveries are kept in order.
	for i := perHour - 1; i >= 0; i-- {
		a.Note("bob", now.Add(time.Duration(i)*8*time.Second))
	}
	at := now.Add(time.Duration(perHour) * 8 * time.Second)
	until, held := a.HeldUntil("bob", at)
	if !held {
		t.Fatalf("not held at %d writes an hour", perHour)
	}
	if want := now.Add(time.Hour); !until.Equal(want) {
		t.Errorf("until = %v, want %v", until, want)
	}
}

func TestAccountWritesBounded(t *testing.T) {
	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.UTC)
	var a AccountWrites
	a.Note("", now)
	if len(a.acct) != 0 {
		t.Fatal("an empty login was counted")
	}
	for i := 0; i < maxAccountWrites+50; i++ {
		a.Note("busy", now.Add(time.Duration(i)*time.Second))
	}
	if n := len(a.acct["busy"]); n != maxAccountWrites {
		t.Errorf("kept %d writes for one account, want %d", n, maxAccountWrites)
	}
	for i := 0; i < maxWriteAccounts+10; i++ {
		a.Note(fmt.Sprintf("u%d", i), now.Add(time.Duration(maxAccountWrites+50+i)*time.Second))
	}
	if n := len(a.acct); n > maxWriteAccounts {
		t.Errorf("kept %d accounts, want at most %d", n, maxWriteAccounts)
	}
	if _, ok := a.acct[fmt.Sprintf("u%d", maxWriteAccounts+9)]; !ok {
		t.Error("the newest account was dropped")
	}
	// Writes older than an hour are dropped as new ones come.
	later := now.Add(3 * time.Hour)
	a.Note("busy", later)
	if n := len(a.acct["busy"]); n != 1 {
		t.Errorf("kept %d writes after an hour, want 1", n)
	}
}

// fakeWriteStore is a WriteStore in memory that fails while err is set.
type fakeWriteStore struct {
	mu     sync.Mutex
	writes map[string][]time.Time
	err    error
	leasts []int
}

func (f *fakeWriteStore) NoteAccountWrite(_ context.Context, login string, at time.Time, _, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return f.err
	}
	if f.writes == nil {
		f.writes = map[string][]time.Time{}
	}
	f.writes[login] = mergeTimes(f.writes[login], []time.Time{at})
	return nil
}

func (f *fakeWriteStore) AccountWritesSince(_ context.Context, logins []string, since time.Time, least int) (map[string][]time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.leasts = append(f.leasts, least)
	if f.err != nil {
		return nil, f.err
	}
	out := map[string][]time.Time{}
	for k, w := range f.writes {
		if logins != nil && !slices.Contains(logins, k) {
			continue
		}
		w = pruneBefore(w, since)
		if len(w) > 0 && len(w) >= least {
			out[k] = w
		}
	}
	return out, nil
}

// #3377: with a store, writes go to it, and a read it fails holds the
// account (fail closed); a write it fails to save is kept in memory and
// counted with the saved ones.
func TestAccountWritesStore(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	perMin := int(WriteHoldShare * SecondaryPerMinute)
	st := &fakeWriteStore{}
	var logged []error
	var a AccountWrites
	a.UseStore(st, func(err error) { logged = append(logged, err) })
	for i := 0; i < perMin-1; i++ {
		a.Note("Bot", now)
	}
	if len(st.writes["bot"]) != perMin-1 || len(a.acct) != 0 {
		t.Fatalf("saved %d, kept %d in memory", len(st.writes["bot"]), len(a.acct))
	}
	if _, held := a.HeldUntil("bot", now); held {
		t.Fatal("held under the limit")
	}
	if got := a.Held(now); got != nil {
		t.Fatalf("Held under the limit = %v", got)
	}
	if st.leasts[len(st.leasts)-1] != perMin {
		t.Errorf("Held read accounts with at least %d writes, want %d", st.leasts[len(st.leasts)-1], perMin)
	}

	// The database fails a write: kept in memory and counted with it.
	boom := errors.New("database down")
	st.err = boom
	a.Note("bot", now)
	st.err = nil
	if len(a.acct["bot"]) != 1 || len(logged) != 1 {
		t.Fatalf("kept %d in memory, logged %v", len(a.acct["bot"]), logged)
	}
	until, held := a.HeldUntil("bot", now)
	if !held || !until.Equal(now.Add(time.Minute)) {
		t.Fatalf("saved and kept writes reach the limit: held %v until %v", held, until)
	}
	if got := a.Held(now); len(got) != 1 || !got["bot"].Equal(until) {
		t.Fatalf("Held = %v, want bot until %v", got, until)
	}
	if st.leasts[len(st.leasts)-1] != perMin-1 {
		t.Errorf("with 1 write kept here, Held read accounts with at least %d writes, want %d", st.leasts[len(st.leasts)-1], perMin-1)
	}

	// The database can't be read: the account asked about is held, and so
	// are those last seen held.
	st.err = boom
	if until, held := a.HeldUntil("someone", now); !held || !until.Equal(now.Add(errHold)) {
		t.Errorf("unreadable database: someone held %v until %v, want held until %v", held, until, now.Add(errHold))
	}
	later := now.Add(30 * time.Second)
	if got := a.Held(later); len(got) != 1 || !got["bot"].Equal(later.Add(errHold)) {
		t.Errorf("unreadable database: Held = %v, want bot until %v", got, later.Add(errHold))
	}
	st.err = nil
	if got := a.Held(now.Add(2 * time.Minute)); got != nil {
		t.Errorf("database back, hold over: Held = %v", got)
	}
}

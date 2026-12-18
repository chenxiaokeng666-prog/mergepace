package github

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// Bounds of AccountWrites.
const (
	// maxWriteAccounts is how many accounts AccountWrites keeps counts
	// for. Past it, the account whose newest write is oldest is dropped.
	maxWriteAccounts = 2000
	// maxAccountWrites is how many writes it keeps per account: enough to
	// see WriteHoldShare of both secondary limits (the hourly one is the
	// larger), so a hold is never missed for lack of history.
	maxAccountWrites = int(WriteHoldShare * SecondaryPerHour)
)

// AccountWrites counts the content-creating requests (pull requests,
// issues, comments, reviews) each GitHub account made, as the App's
// webhooks report them, so the agents that run as an account can wait
// before GitHub's secondary limits on content creation stop them (launch
// design, "Limits" › "The agents'"; #573). GitHub counts those limits per
// account, and a webhook names only the account that wrote, so this
// counts per account (by lower-case login).
//
// With a WriteStore (UseStore), the write times are kept in the database,
// so every server copy counts the writes any copy got, and a restart
// keeps them (#3377); a read the database fails holds the account (fail
// closed), and a write it fails to save is kept here instead and counted
// with the database's. Without one, they are kept in memory: each copy
// counts the deliveries it gets, and a restart starts the counts again.
// Either way at most maxWriteAccounts accounts of at most maxAccountWrites
// writes each are kept. The zero value is ready to use (in memory).
type AccountWrites struct {
	mu   sync.Mutex
	acct map[string][]time.Time // lower-case login → write times, oldest first
	// store keeps the writes when set (UseStore); acct then holds only
	// the writes it failed to save. logErr reports its errors.
	store  WriteStore
	logErr func(error)
	// lastHeld is the accounts held at the last read of every account
	// that worked, kept while their holds last: Held answers with them
	// when the database can't be read.
	lastHeld map[string]time.Time
}

// WriteStore keeps the accounts' write times for every server copy
// (store.DB is one). Logins are lower case.
type WriteStore interface {
	// NoteAccountWrite saves one write by login at at, drops the writes
	// not after at less an hour, keeps the newest maxWrites of login's
	// and at most maxAccounts accounts (those whose newest write is
	// newest).
	NoteAccountWrite(ctx context.Context, login string, at time.Time, maxAccounts, maxWrites int) error
	// AccountWritesSince reads the write times after since, oldest first,
	// of the accounts in logins (every account when logins is nil) that
	// have at least least of them.
	AccountWritesSince(ctx context.Context, logins []string, since time.Time, least int) (map[string][]time.Time, error)
}

// storeWait bounds each WriteStore call.
const storeWait = 5 * time.Second

// errHold is how long a database that can't be read holds an account: the
// next question asks again.
const errHold = time.Minute

// UseStore keeps the writes in st from now on; logErr (optional) reports
// its errors. Call it before the first Note.
func (a *AccountWrites) UseStore(st WriteStore, logErr func(error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.store, a.logErr = st, logErr
}

func (a *AccountWrites) storeOf() (WriteStore, func(error)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	logErr := a.logErr
	if logErr == nil {
		logErr = func(error) {}
	}
	return a.store, logErr
}

// Note counts one write by login at at. An empty login counts nothing.
func (a *AccountWrites) Note(login string, at time.Time) {
	login = strings.ToLower(strings.TrimSpace(login))
	if login == "" {
		return
	}
	if st, logErr := a.storeOf(); st != nil {
		ctx, cancel := context.WithTimeout(context.Background(), storeWait)
		err := st.NoteAccountWrite(ctx, login, at, maxWriteAccounts, maxAccountWrites)
		cancel()
		if err == nil {
			return
		}
		// Not saved: kept here, and counted with the database's.
		logErr(err)
	}
	a.noteLocal(login, at)
}

// noteLocal keeps one write by login at at in memory.
func (a *AccountWrites) noteLocal(login string, at time.Time) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.acct == nil {
		a.acct = map[string][]time.Time{}
	}
	w, known := a.acct[login]
	if !known && len(a.acct) >= maxWriteAccounts {
		a.evictLocked(at)
	}
	w = pruneBefore(w, at.Add(-time.Hour))
	// Deliveries may arrive out of order: keep the times sorted.
	i := sort.Search(len(w), func(i int) bool { return w[i].After(at) })
	w = append(w, time.Time{})
	copy(w[i+1:], w[i:])
	w[i] = at
	if len(w) > maxAccountWrites {
		w = append(w[:0:0], w[len(w)-maxAccountWrites:]...)
	}
	a.acct[login] = w
}

// evictLocked makes room for one more account: it drops the accounts with
// no write in the hour before now, or else the one whose newest write is
// oldest (a.mu held).
func (a *AccountWrites) evictLocked(now time.Time) {
	oldest, at := "", time.Time{}
	for k, w := range a.acct {
		if len(w) == 0 || !w[len(w)-1].After(now.Add(-time.Hour)) {
			delete(a.acct, k)
			continue
		}
		if last := w[len(w)-1]; oldest == "" || last.Before(at) {
			oldest, at = k, last
		}
	}
	if len(a.acct) >= maxWriteAccounts && oldest != "" {
		delete(a.acct, oldest)
	}
}

// pruneBefore drops the times not after cut from w (oldest first).
func pruneBefore(w []time.Time, cut time.Time) []time.Time {
	i := 0
	for i < len(w) && !w[i].After(cut) {
		i++
	}
	if i == 0 {
		return w
	}
	return append(w[:0:0], w[i:]...)
}

// HeldUntil says until when the agents that run as login should start no
// new work (held true): its writes in the last minute or hour reached
// WriteHoldShare of GitHub's secondary limit for that window. With a
// WriteStore it reads the database, and a database that can't be read
// holds login for errHold (fail closed). It never calls GitHub.
func (a *AccountWrites) HeldUntil(login string, now time.Time) (until time.Time, held bool) {
	login = strings.ToLower(strings.TrimSpace(login))
	if login == "" {
		return time.Time{}, false
	}
	st, logErr := a.storeOf()
	if st == nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		return accountHold(a.acct[login], now)
	}
	ctx, cancel := context.WithTimeout(context.Background(), storeWait)
	saved, err := st.AccountWritesSince(ctx, []string{login}, now.Add(-time.Hour), 0)
	cancel()
	if err != nil {
		logErr(err)
		return now.Add(errHold), true
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return accountHold(mergeTimes(saved[login], a.acct[login]), now)
}

// Held lists every account held at now (lower-case login → until when).
// It is nil when none is. With a WriteStore it reads the database; when
// that fails, the accounts held at the last read that worked stay held,
// each for at least errHold more, and so does every account with a write
// kept in memory in the last hour (fail closed).
func (a *AccountWrites) Held(now time.Time) map[string]time.Time {
	st, logErr := a.storeOf()
	if st == nil {
		a.mu.Lock()
		defer a.mu.Unlock()
		var out map[string]time.Time
		for k, w := range a.acct {
			if until, ok := accountHold(w, now); ok {
				if out == nil {
					out = map[string]time.Time{}
				}
				out[k] = until
			}
		}
		return out
	}
	// Only accounts with at least the smaller threshold's writes in the
	// hour can be held, less those kept here.
	least := min(int(WriteHoldShare*SecondaryPerMinute), int(WriteHoldShare*SecondaryPerHour))
	a.mu.Lock()
	kept := 0
	for _, w := range a.acct {
		kept = max(kept, len(w))
	}
	a.mu.Unlock()
	least = max(1, least-kept)
	ctx, cancel := context.WithTimeout(context.Background(), storeWait)
	saved, err := st.AccountWritesSince(ctx, nil, now.Add(-time.Hour), least)
	cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		logErr(err)
		var out map[string]time.Time
		hold := func(k string, until time.Time) {
			if out == nil {
				out = map[string]time.Time{}
			}
			if least := now.Add(errHold); until.Before(least) {
				until = least
			}
			out[k] = until
		}
		for k, until := range a.lastHeld {
			if now.Before(until) {
				hold(k, until)
			}
		}
		for k, w := range a.acct {
			if len(w) > 0 && w[len(w)-1].After(now.Add(-time.Hour)) {
				hold(k, out[k])
			}
		}
		return out
	}
	var out map[string]time.Time
	check := func(k string, w []time.Time) {
		if until, ok := accountHold(mergeTimes(w, a.acct[k]), now); ok {
			if out == nil {
				out = map[string]time.Time{}
			}
			out[k] = until
		}
	}
	for k, w := range saved {
		check(k, w)
	}
	for k := range a.acct {
		if _, done := saved[k]; !done {
			check(k, nil)
		}
	}
	a.lastHeld = out
	return out
}

// mergeTimes is a and b (each oldest first) in one list, oldest first.
func mergeTimes(a, b []time.Time) []time.Time {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := make([]time.Time, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if b[j].Before(a[i]) {
			out = append(out, b[j])
			j++
		} else {
			out = append(out, a[i])
			i++
		}
	}
	out = append(out, a[i:]...)
	return append(out, b[j:]...)
}

// accountHold is until when writes (oldest first) keep an account held
// at now, if they do.
func accountHold(writes []time.Time, now time.Time) (until time.Time, held bool) {
	if t, ok := writeHold(writes, now, time.Minute, int(WriteHoldShare*SecondaryPerMinute)); ok && t.After(until) {
		until = t
	}
	if t, ok := writeHold(writes, now, time.Hour, int(WriteHoldShare*SecondaryPerHour)); ok && t.After(until) {
		until = t
	}
	return until, now.Before(until)
}

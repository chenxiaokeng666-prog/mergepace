package web

// The time this copy has a request in flight (#4917, #4895 item 7): a host
// that bills per request (Cloud Run's request-based billing) charges for
// the time at least one request is in flight, so it costs less than an
// always-on copy only while that share stays below about 75%. The
// countInFlight middleware measures it per UTC hour, long requests
// included (an agent's wait, a page's live changes); each hour's busy and
// up time are saved per copy in the database (store.InFlightHour), so a
// restart or a deploy keeps the week, and once a day one copy logs the
// share of the last 7 days in plain words. Bounded: one row per copy and
// hour, nothing per request, and only the hours not saved yet in memory.

import (
	"context"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// InFlightStore keeps each copy's hours (*store.DB). Without it nothing is
// saved and no line is logged.
type InFlightStore interface {
	SaveInFlight(ctx context.Context, copy string, hours []store.InFlightHour, now time.Time) error
	InFlightSince(ctx context.Context, since time.Time) (busy, up time.Duration, err error)
	ClaimInFlightLog(ctx context.Context, at time.Time) (bool, error)
}

const (
	// inFlightSaveEvery is how often the hours are saved at most (and at
	// each hour's turn): the persister's save calls SaveInFlight, and in
	// requests mode a request that ends does.
	inFlightSaveEvery = time.Minute
	// inFlightShareOver is how far back the logged share reads.
	inFlightShareOver = 7 * 24 * time.Hour
	// inFlightSaveWait bounds one save, from a request in requests mode.
	inFlightSaveWait = 5 * time.Second
	// inFlightBreakEven is the share above which request-based billing
	// costs more than instance-based (#4895).
	inFlightBreakEven = 75
)

// inFlight is this copy's count. Its hours from `from` on are not saved
// for good yet: from is the hour of the last save, rewritten (absolute
// numbers) at the next one.
type inFlight struct {
	copy    string
	started time.Time

	mu    sync.Mutex
	n     int                         // requests in flight
	since time.Time                   // when n last went from 0 to 1
	busy  map[time.Time]time.Duration // finished busy time by UTC hour, hours >= from
	from  time.Time                   // the first hour not saved for good
	saved time.Time                   // the last save, zero before one
	// logDay is the UTC day this copy last asked to log the daily line.
	logDay time.Time

	saving atomic.Bool // one save at a time
}

func newInFlight(copy string, now time.Time) *inFlight {
	return &inFlight{copy: copy, started: now, from: hourOf(now), busy: map[time.Time]time.Duration{}}
}

func hourOf(t time.Time) time.Time { return t.UTC().Truncate(time.Hour) }

// overlap is the part of [a, b) inside the hour starting at h.
func overlap(a, b, h time.Time) time.Duration {
	a, b = later(a, h), earlier(b, h.Add(time.Hour))
	if !b.After(a) {
		return 0
	}
	return b.Sub(a)
}

func later(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// floor is the first hour still worth keeping at now.
func (f *inFlight) floorLocked(now time.Time) time.Time {
	return later(f.from, hourOf(now).Add(-store.KeepInFlight))
}

func (f *inFlight) begin(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.n == 0 {
		f.since = now
	}
	f.n++
}

func (f *inFlight) end(now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.n--
	if f.n > 0 {
		return
	}
	f.n = 0
	// Hours older than the window are no use, with a database or not
	// (without one nothing is saved, so from never moves): keep the map
	// bounded.
	old := hourOf(now).Add(-store.KeepInFlight)
	for h := range f.busy {
		if h.Before(old) {
			delete(f.busy, h)
		}
	}
	// Overlapping requests count once: the busy span runs from the first
	// one's start to the last one's end. Hours before floor are saved
	// already (the span counted as open then) or too old.
	for h := later(hourOf(f.since), f.floorLocked(now)); h.Before(now); h = h.Add(time.Hour) {
		if d := overlap(f.since, now, h); d > 0 {
			f.busy[h] += d
		}
	}
}

// snapshot is every hour from floor to now's: busy (an open span counted
// up to now) and up.
func (f *inFlight) snapshotLocked(now time.Time) []store.InFlightHour {
	var out []store.InFlightHour
	for h := later(f.floorLocked(now), hourOf(f.started)); !h.After(hourOf(now)); h = h.Add(time.Hour) {
		busy := f.busy[h]
		if f.n > 0 {
			busy += overlap(f.since, now, h)
		}
		out = append(out, store.InFlightHour{Hour: h, Busy: busy, Up: overlap(f.started, now, h)})
	}
	return out
}

// due reports whether a save is due at now.
func (f *inFlight) due(now time.Time) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.saved.IsZero() || now.Sub(f.saved) >= inFlightSaveEvery || !hourOf(now).Equal(hourOf(f.saved))
}

// countInFlight measures the time this copy has a request in flight; in
// requests mode a request that ends saves the hours when due, before it
// returns, while the host still gives it CPU.
func (s *Server) countInFlight(next http.Handler) http.Handler {
	f := s.inFlightMeter()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.begin(s.now())
		defer func() { f.end(s.now()) }()
		next.ServeHTTP(w, r)
		if s.requestsMode() && s.InFlight != nil && f.due(s.now()) {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), inFlightSaveWait)
			defer cancel()
			if err := s.SaveInFlight(ctx); err != nil {
				s.Log.Warn("couldn't save the time with a request in flight; will try again", "err", err)
			}
		}
	})
}

// inFlightMeter is this copy's count, made at its first use.
func (s *Server) inFlightMeter() *inFlight {
	s.inFlightOnce.Do(func() { s.inFlight = newInFlight(newCopyID(), s.now()) })
	return s.inFlight
}

// SaveInFlight saves this copy's hours when a save is due (about every
// inFlightSaveEvery, and at each hour's turn), and logs the daily line
// when this copy is the first to save on a new UTC day. Without
// InFlight it does nothing. A failed save is tried again at the next one.
func (s *Server) SaveInFlight(ctx context.Context) error {
	if s.InFlight == nil {
		return nil
	}
	f := s.inFlightMeter()
	now := s.now()
	if !f.due(now) || !f.saving.CompareAndSwap(false, true) {
		return nil
	}
	defer f.saving.Store(false)
	f.mu.Lock()
	hours := f.snapshotLocked(now)
	f.mu.Unlock()
	if err := s.InFlight.SaveInFlight(ctx, f.copy, hours, now); err != nil {
		return err
	}
	f.mu.Lock()
	f.saved, f.from = now, later(f.from, hourOf(now))
	for h := range f.busy {
		if h.Before(f.from) {
			delete(f.busy, h)
		}
	}
	day := now.UTC().Truncate(24 * time.Hour)
	logNow := !day.Equal(f.logDay)
	f.mu.Unlock()
	if !logNow {
		return nil
	}
	return s.logInFlight(ctx, f, day, now)
}

// logInFlight logs the share of the last 7 days, once a UTC day across
// copies and restarts (store.ClaimInFlightLog).
func (s *Server) logInFlight(ctx context.Context, f *inFlight, day, now time.Time) error {
	// Read first, claim after: a failed read leaves the day unclaimed, so
	// the next save tries again and the day's line isn't lost.
	busy, up, err := s.InFlight.InFlightSince(ctx, now.Add(-inFlightShareOver))
	if err != nil {
		return err
	}
	first, err := s.InFlight.ClaimInFlightLog(ctx, now)
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.logDay = day
	f.mu.Unlock()
	if !first || up <= 0 {
		return nil
	}
	s.Log.Info(inFlightLine(busy, up))
	return nil
}

// inFlightLine is the daily line, in plain words.
func inFlightLine(busy, up time.Duration) string {
	pct := int((busy*100 + up/2) / up)
	return fmt.Sprintf("time with a request in flight, last 7 days: %d%% (request-based billing costs less below about %d%%)", pct, inFlightBreakEven)
}

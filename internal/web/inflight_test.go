package web

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/store"
)

// memInFlight is InFlightStore in memory: each copy's hours, upserted.
type memInFlight struct {
	mu     sync.Mutex
	rows   map[string]map[time.Time]store.InFlightHour
	logged map[time.Time]bool
	fail   error
	saves  int
}

func newMemInFlight() *memInFlight {
	return &memInFlight{rows: map[string]map[time.Time]store.InFlightHour{}, logged: map[time.Time]bool{}}
}

func (m *memInFlight) SaveInFlight(_ context.Context, copy string, hours []store.InFlightHour, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.saves++
	if m.rows[copy] == nil {
		m.rows[copy] = map[time.Time]store.InFlightHour{}
	}
	for _, h := range hours {
		m.rows[copy][h.Hour] = h
	}
	return nil
}

func (m *memInFlight) InFlightSince(_ context.Context, since time.Time) (busy, up time.Duration, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, hs := range m.rows {
		for h, r := range hs {
			if !h.Before(since.Truncate(time.Hour)) {
				busy, up = busy+r.Busy, up+r.Up
			}
		}
	}
	return busy, up, nil
}

func (m *memInFlight) ClaimInFlightLog(_ context.Context, at time.Time) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	d := at.UTC().Truncate(24 * time.Hour)
	if m.logged[d] {
		return false, nil
	}
	m.logged[d] = true
	return true, nil
}

// hour is what copy saved for the UTC hour h.
func (m *memInFlight) hour(copy string, h time.Time) store.InFlightHour {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.rows[copy][h]
}

// failSince makes InFlightSince fail while err is set.
type failSince struct {
	*memInFlight
	err error
}

func (f *failSince) InFlightSince(ctx context.Context, since time.Time) (time.Duration, time.Duration, error) {
	f.memInFlight.mu.Lock()
	err := f.err
	f.memInFlight.mu.Unlock()
	if err != nil {
		return 0, 0, err
	}
	return f.memInFlight.InFlightSince(ctx, since)
}

type inFlightClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *inFlightClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *inFlightClock) set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

// inFlightServer is a server with a fake clock, the store and its log.
func inFlightServer(clock *inFlightClock, st InFlightStore, logs *bytes.Buffer, mu *sync.Mutex) *Server {
	return &Server{Now: clock.now, InFlight: st, Log: slog.New(slog.NewTextHandler(lockedWriter{mu, logs}, nil))}
}

var inFlightBase = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func inFlightAt(min int) time.Time { return inFlightBase.Add(time.Duration(min) * time.Minute) }

// Overlapping requests count once; a request crossing an hour counts in
// each; time with nothing in flight is up but not busy.
func TestInFlightOverlapAndHourTurn(t *testing.T) {
	t.Parallel()
	clock := &inFlightClock{t: inFlightAt(0)}
	st := newMemInFlight()
	var logs bytes.Buffer
	var mu sync.Mutex
	s := inFlightServer(clock, st, &logs, &mu)
	f := s.inFlightMeter()

	f.begin(inFlightAt(5))  // A
	f.begin(inFlightAt(10)) // B, overlapping A
	f.end(inFlightAt(20))   // A ends: B still in flight
	f.end(inFlightAt(30))   // B ends: 5..30 is one span
	f.begin(inFlightAt(50)) // C, crossing the hour's turn
	f.end(inFlightAt(70))

	clock.set(inFlightAt(80))
	if err := s.SaveInFlight(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := st.hour(f.copy, inFlightAt(0)); got.Busy != 35*time.Minute || got.Up != time.Hour {
		t.Fatalf("12:00: %+v; want busy 35m (5..30 once, 50..60), up 1h", got)
	}
	if got := st.hour(f.copy, inFlightAt(60)); got.Busy != 10*time.Minute || got.Up != 20*time.Minute {
		t.Fatalf("13:00: %+v; want busy 10m, up 20m", got)
	}
}

// A long request is saved while still in flight, and counted once when it
// ends after the hour turned; saves are due only every minute or at the
// hour's turn; a failed save keeps the hours for the next one.
func TestInFlightLongRequestSavedOnce(t *testing.T) {
	t.Parallel()
	clock := &inFlightClock{t: inFlightAt(0)}
	st := newMemInFlight()
	var logs bytes.Buffer
	var mu sync.Mutex
	s := inFlightServer(clock, st, &logs, &mu)
	f := s.inFlightMeter()
	ctx := context.Background()

	f.begin(inFlightAt(40))
	clock.set(inFlightAt(50))
	if err := s.SaveInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	if got := st.hour(f.copy, inFlightAt(0)); got.Busy != 10*time.Minute {
		t.Fatalf("open request at 12:50: busy %v; want 10m", got.Busy)
	}
	// Not due again within the minute.
	clock.set(inFlightAt(50).Add(30 * time.Second))
	if err := s.SaveInFlight(ctx); err != nil || st.saves != 1 {
		t.Fatalf("saves %d, err %v; want 1 (not due)", st.saves, err)
	}
	// The hour turned: saved, the open span split over both hours.
	clock.set(inFlightAt(61))
	if err := s.SaveInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	if got := st.hour(f.copy, inFlightAt(0)); got.Busy != 20*time.Minute || got.Up != time.Hour {
		t.Fatalf("12:00 after the turn: %+v; want busy 20m, up 1h", got)
	}
	f.end(inFlightAt(70))
	// A failed save loses nothing.
	st.fail = errors.New("database away")
	clock.set(inFlightAt(75))
	if err := s.SaveInFlight(ctx); err == nil {
		t.Fatal("a failed save reported no error")
	}
	st.fail = nil
	clock.set(inFlightAt(76))
	if err := s.SaveInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	if got := st.hour(f.copy, inFlightAt(0)); got.Busy != 20*time.Minute {
		t.Fatalf("12:00 at the end: busy %v; want 20m (not counted twice)", got.Busy)
	}
	if got := st.hour(f.copy, inFlightAt(60)); got.Busy != 10*time.Minute || got.Up != 16*time.Minute {
		t.Fatalf("13:00 at the end: %+v; want busy 10m, up 16m", got)
	}
}

// The daily line reads the 7-day share from the saved rows, a restarted
// copy's included, and is logged once a UTC day across copies.
func TestInFlightShareAfterRestart(t *testing.T) {
	t.Parallel()
	clock := &inFlightClock{t: inFlightAt(0)}
	st := newMemInFlight()
	var logs bytes.Buffer
	var mu sync.Mutex
	ctx := context.Background()

	// The first copy: busy 30 of its 60 minutes, then it stops.
	old := inFlightServer(clock, st, &logs, &mu)
	f := old.inFlightMeter()
	f.begin(inFlightAt(0))
	f.end(inFlightAt(30))
	clock.set(inFlightAt(60))
	if err := old.SaveInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	logs.Reset() // its own first line of the day
	mu.Unlock()

	// The next day a new copy starts, busy 10 of its 60 minutes.
	next := inFlightBase.Add(24 * time.Hour)
	clock.set(next)
	s := inFlightServer(clock, st, &logs, &mu)
	g := s.inFlightMeter()
	g.begin(next)
	g.end(next.Add(10 * time.Minute))
	clock.set(next.Add(time.Hour))
	if err := s.SaveInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := logs.String()
	mu.Unlock()
	// (30m + 10m) of 2h: 33%.
	want := "time with a request in flight, last 7 days: 33% (request-based billing costs less below about 75%)"
	if strings.Count(got, want) != 1 {
		t.Fatalf("log:\n%s\nwant once: %s", got, want)
	}
	// A third copy the same day logs nothing more.
	other := inFlightServer(clock, st, &logs, &mu)
	other.inFlightMeter()
	if err := other.SaveInFlight(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got = logs.String()
	mu.Unlock()
	if strings.Count(got, "time with a request in flight") != 1 {
		t.Fatalf("a second line the same day:\n%s", got)
	}
}

// In requests mode a request that ends saves the hours itself; in always
// mode it leaves them to the persister's save.
func TestInFlightRequestSavesInRequestsMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []duework.Mode{duework.Always, duework.Requests} {
		clock := &inFlightClock{t: inFlightAt(0)}
		st := newMemInFlight()
		var logs bytes.Buffer
		var mu sync.Mutex
		s := inFlightServer(clock, st, &logs, &mu)
		s.Background = mode
		h := s.countInFlight(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			clock.set(inFlightAt(3))
		}))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
		want := 0
		if mode == duework.Requests {
			want = 1
		}
		if st.saves != want {
			t.Fatalf("%v: %d saves; want %d", mode, st.saves, want)
		}
		if want == 1 {
			if got := st.hour(s.inFlightMeter().copy, inFlightAt(0)); got.Busy != 3*time.Minute {
				t.Fatalf("saved busy %v; want 3m", got.Busy)
			}
		}
	}
}

// Without a store nothing is saved and nothing fails.
func TestInFlightWithoutStore(t *testing.T) {
	t.Parallel()
	clock := &inFlightClock{t: inFlightAt(0)}
	s := &Server{Now: clock.now, Log: slog.New(slog.DiscardHandler), Background: duework.Requests}
	h := s.countInFlight(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if err := s.SaveInFlight(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// Without a database the busy map stays bounded over many simulated hours.
func TestInFlightBusyBoundedWithoutStore(t *testing.T) {
	t.Parallel()
	clock := &inFlightClock{t: inFlightAt(0)}
	s := &Server{Now: clock.now, Log: slog.New(slog.DiscardHandler)}
	f := s.inFlightMeter()
	for i := 0; i < 30*24; i++ {
		f.begin(inFlightAt(i*60 + 5))
		f.end(inFlightAt(i*60 + 10))
	}
	f.mu.Lock()
	n := len(f.busy)
	f.mu.Unlock()
	if max := int(store.KeepInFlight/time.Hour) + 1; n > max {
		t.Fatalf("%d hours kept; want at most %d", n, max)
	}
}

// A failed read of the share doesn't use up the day: the next save logs it.
func TestInFlightLogRetriesAfterFailedRead(t *testing.T) {
	t.Parallel()
	clock := &inFlightClock{t: inFlightAt(0)}
	st := &failSince{memInFlight: newMemInFlight(), err: errors.New("db down")}
	var logs bytes.Buffer
	var mu sync.Mutex
	s := inFlightServer(clock, st, &logs, &mu)
	f := s.inFlightMeter()
	f.begin(inFlightAt(0))
	f.end(inFlightAt(30))
	clock.set(inFlightAt(60))
	if err := s.SaveInFlight(context.Background()); err == nil {
		t.Fatal("want the read error")
	}
	st.memInFlight.mu.Lock()
	st.err = nil
	st.memInFlight.mu.Unlock()
	clock.set(inFlightAt(62))
	if err := s.SaveInFlight(context.Background()); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := logs.String()
	mu.Unlock()
	if !strings.Contains(got, "time with a request in flight") {
		t.Fatalf("no line after the retry:\n%s", got)
	}
}

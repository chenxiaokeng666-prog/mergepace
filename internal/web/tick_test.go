package web

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/store"
)

// memDueWork is duework.Store in memory, for tests without a database:
// each (job, repository) pair with its next due time, failures and lease.
type memDueWork struct {
	mu    sync.Mutex
	pairs map[[2]string]*store.DuePair
}

func newMemDueWork() *memDueWork { return &memDueWork{pairs: map[[2]string]*store.DuePair{}} }

func (m *memDueWork) SyncDueWork(_ context.Context, job string, repos []string, now time.Time) (added, dropped int64, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	keep := map[string]bool{}
	for _, r := range repos {
		keep[r] = true
		if _, ok := m.pairs[[2]string{job, r}]; !ok {
			m.pairs[[2]string{job, r}] = &store.DuePair{Job: job, Repo: r, Next: now}
			added++
		}
	}
	for k := range m.pairs {
		if k[0] == job && !keep[k[1]] {
			delete(m.pairs, k)
			dropped++
		}
	}
	return added, dropped, nil
}

func (m *memDueWork) WakeDueWork(_ context.Context, job, repo string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.pairs[[2]string{job, repo}]; ok {
		p.Next = at
	}
	return nil
}

func (m *memDueWork) DueWork(_ context.Context, jobs []string, now time.Time, n int) ([]store.DuePair, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	named := map[string]bool{}
	for _, j := range jobs {
		named[j] = true
	}
	var out []store.DuePair
	for _, p := range m.pairs {
		if named[p.Job] && !p.Next.IsZero() && !p.Next.After(now) && !p.HeldUntil.After(now) {
			out = append(out, *p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Next.Before(out[j].Next) })
	if len(out) > n {
		out = out[:n]
	}
	return out, nil
}

func (m *memDueWork) TakeDueWork(_ context.Context, job, repo, holder string, now, until time.Time) (bool, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pairs[[2]string{job, repo}]
	if !ok || p.Next.IsZero() || p.Next.After(now) || p.HeldUntil.After(now) {
		return false, 0, nil
	}
	p.Holder, p.HeldUntil = holder, until
	return true, p.Failures, nil
}

func (m *memDueWork) DoneDueWork(_ context.Context, job, repo, holder string, ran, next time.Time, failures int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.pairs[[2]string{job, repo}]
	if !ok || p.Holder != holder {
		return false, nil
	}
	p.LastRun, p.Next, p.Failures, p.Holder, p.HeldUntil = ran, next, failures, "", time.Time{}
	return true, nil
}

// tickNow is the fixed time of the tick tests' clock, which never moves.
var tickNow = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

// testDue is a scheduler on memory whose clock never moves, with s's own
// jobs registered (UseDueWork) and a job "count" that counts its runs.
func testDue(t *testing.T, s *Server) *atomic.Int32 {
	t.Helper()
	return testDueAt(t, s, func() time.Time { return tickNow })
}

// testDueAt is testDue on the clock now, for a test that has to move the
// scheduler's time (past a back-off) without moving the server's.
func testDueAt(t *testing.T, s *Server, now func() time.Time) *atomic.Int32 {
	t.Helper()
	d, err := duework.New(newMemDueWork(), duework.Options{Holder: "test-copy", Now: now, Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.UseDueWork(d); err != nil {
		t.Fatal(err)
	}
	var runs atomic.Int32
	if err := d.Register(duework.Job{Name: "count", Run: func(context.Context, string, time.Time) (time.Time, error) {
		runs.Add(1)
		return time.Time{}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	return &runs
}

// tickServer is a bare server with a due-work scheduler and secret.
func tickServer(t *testing.T, secret string) (*Server, *atomic.Int32) {
	t.Helper()
	s := &Server{Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return tickNow }, jobs: map[string]*job{}, TickSecret: secret}
	return s, testDue(t, s)
}

func postTick(s *Server, auth string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, TickPath, nil)
	if auth != "" {
		r.Header.Set("Authorization", auth)
	}
	w := httptest.NewRecorder()
	s.tick(w, r)
	return w
}

// A tick with the right token runs the due work and answers with a short
// summary of what ran.
func TestTickRunsDueWork(t *testing.T) {
	t.Parallel()
	s, runs := tickServer(t, "tick-secret-1")
	w := postTick(s, "Bearer tick-secret-1")
	if w.Code != http.StatusOK {
		t.Fatalf("tick answered %d: %s", w.Code, w.Body)
	}
	if runs.Load() != 1 {
		t.Errorf("the due job ran %d times, want 1", runs.Load())
	}
	var a tickAnswer
	if err := json.Unmarshal(w.Body.Bytes(), &a); err != nil {
		t.Fatal(err)
	}
	if a.Ran != 1 || a.Failed != 0 || a.StillDue != 0 || a.Stopped != duework.StopDone {
		t.Errorf("summary = %+v, want 1 ran, none failed or still due, stopped done", a)
	}
	// Nothing is due any more: a second tick runs nothing.
	if w := postTick(s, "Bearer tick-secret-1"); w.Code != http.StatusOK || runs.Load() != 1 {
		t.Errorf("second tick: %d, job ran %d times, want 200 and still 1", w.Code, runs.Load())
	}
}

// A missing or wrong token gets 401 with no detail, and runs nothing.
func TestTickRefusesWrongToken(t *testing.T) {
	t.Parallel()
	s, runs := tickServer(t, "tick-secret-1")
	for _, auth := range []string{"", "Bearer ", "Bearer tick-secret-2", "Bearer tick-secret-1x", "Bearer tick-secret", "tick-secret-1", "bearer tick-secret-2", "BEARER tick-secret-1x", "Bearer  tick-secret-1", "Basic dGljay1zZWNyZXQtMQ=="} {
		w := postTick(s, auth)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("%q: answered %d, want 401", auth, w.Code)
		}
		if body := strings.TrimSpace(w.Body.String()); body != "Unauthorized" {
			t.Errorf("%q: body %q gives detail", auth, body)
		}
	}
	if runs.Load() != 0 {
		t.Errorf("a refused tick ran the job %d times", runs.Load())
	}
}

// The scheme is case-insensitive (RFC 7235): schedulers that send "bearer"
// or "BEARER" are accepted with the right token.
func TestTickAcceptsAnySchemeCase(t *testing.T) {
	t.Parallel()
	s, runs := tickServer(t, "tick-secret-1")
	for _, auth := range []string{"bearer tick-secret-1", "BEARER tick-secret-1"} {
		if w := postTick(s, auth); w.Code != http.StatusOK {
			t.Errorf("%q: answered %d, want 200", auth, w.Code)
		}
	}
	if runs.Load() != 1 {
		t.Errorf("the due job ran %d times, want 1", runs.Load())
	}
}

// A request's slice ends a slow job when the slice is spent, so a page
// answer is never held for the whole run limit.
func TestSliceCutsSlowJob(t *testing.T) {
	t.Parallel()
	s := &Server{Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return tickNow }, jobs: map[string]*job{}, Background: duework.Requests}
	testDue(t, s)
	var cut atomic.Bool
	if err := s.Due.Register(duework.Job{Name: "slow", Run: func(ctx context.Context, _ string, _ time.Time) (time.Time, error) {
		select {
		case <-ctx.Done():
			cut.Store(true)
			return time.Time{}, ctx.Err()
		case <-time.After(15 * time.Second): // a broken slice waits for this
			return time.Time{}, nil
		}
	}}); err != nil {
		t.Fatal(err)
	}
	h := s.dueSlice(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if !cut.Load() {
		t.Error("the slow job wasn't cut short when the slice was spent")
	}
}

// Without MERGEPACE_TICK_SECRET the tick is off: 404, whatever is sent.
func TestTickOffWithoutSecret(t *testing.T) {
	t.Parallel()
	s, runs := tickServer(t, "")
	for _, auth := range []string{"", "Bearer ", "Bearer anything"} {
		if w := postTick(s, auth); w.Code != http.StatusNotFound {
			t.Errorf("%q: answered %d, want 404", auth, w.Code)
		}
	}
	if runs.Load() != 0 {
		t.Errorf("the tick ran the job %d times while off", runs.Load())
	}
}

// Without a database there is no scheduler: the signed tick says what to
// set.
func TestTickWithoutDatabase(t *testing.T) {
	t.Parallel()
	s := &Server{Log: slog.New(slog.DiscardHandler), Now: func() time.Time { return tickNow }, TickSecret: "tick-secret-1"}
	w := postTick(s, "Bearer tick-secret-1")
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "DATABASE_URL") {
		t.Errorf("answered %d %s, want 503 naming DATABASE_URL", w.Code, w.Body)
	}
}

// The tick is a route, outside sign-in, and its secret stays out of the
// log.
func TestTickRoute(t *testing.T) {
	t.Parallel()
	var logs strings.Builder
	var mu sync.Mutex
	var runs *atomic.Int32
	wt := newWebTest(t, withQuietReports(), withServer(func(s *Server) {
		s.TickSecret = "tick-secret-route"
		s.Log = slog.New(slog.NewTextHandler(lockedWriter{&mu, &logs}, nil))
		runs = testDue(t, s)
	}))
	req, _ := http.NewRequest(http.MethodPost, wt.Srv.URL+TickPath, nil)
	req.Header.Set("Authorization", "Bearer tick-secret-route")
	resp, err := wt.Srv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || runs.Load() != 1 {
		t.Fatalf("tick answered %d (%s), job ran %d times", resp.StatusCode, b, runs.Load())
	}
	mu.Lock()
	out := logs.String()
	mu.Unlock()
	if !strings.Contains(out, "background tick") || !strings.Contains(out, "ran=1") {
		t.Errorf("no tick line with its counts in the log:\n%s", out)
	}
	if strings.Contains(out, "tick-secret-route") {
		t.Errorf("the tick secret is in the log:\n%s", out)
	}
}

// In requests mode each normal request runs a slice of due work before it
// returns; in always mode it doesn't.
func TestRequestRunsSliceOnlyInRequestsMode(t *testing.T) {
	t.Parallel()
	for _, mode := range []duework.Mode{"", duework.Always, duework.Requests} {
		t.Run(string(mode), func(t *testing.T) {
			t.Parallel()
			var runs *atomic.Int32
			wt := newWebTest(t, withQuietReports(), withServer(func(s *Server) {
				s.Background = mode
				runs = testDue(t, s)
			}))
			code, _ := get(t, wt.Srv.Client(), wt.Srv.URL+"/")
			if code != http.StatusOK {
				t.Fatalf("%q: / answered %d", mode, code)
			}
			// The slice ran before the reply ended, so it shows at once.
			want := int32(0)
			if mode == duework.Requests {
				want = 1
			}
			if runs.Load() != want {
				t.Errorf("mode %q: a request ran the due job %d times, want %d", mode, runs.Load(), want)
			}
		})
	}
}

// The streams that stay open, the tick, health checks and static files run
// no slice; pages, the API and the connector's calls do.
func TestNoSlice(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		method, path string
		skip         bool
	}{
		{"GET", "/r/acme/app/changes", true},
		{"GET", "/api/v1/work/wait", true},
		{"GET", "/mcp", true},
		{"POST", TickPath, true},
		{"GET", "/healthz", true},
		{"GET", "/readyz", true},
		{"GET", "/static/app.css", true},
		{"GET", "/r/acme/app", false},
		{"GET", "/r/acme/app/live", false},
		{"POST", "/mcp", false},
		{"POST", "/api/v1/next", false},
		{"POST", "/webhooks/github", false},
	} {
		if got := noSlice(httptest.NewRequest(c.method, c.path, nil)); got != c.skip {
			t.Errorf("%s %s: noSlice = %v, want %v", c.method, c.path, got, c.skip)
		}
	}
}

// replayRows counts the writes of shared Report reads.
type replayRows struct{ updates atomic.Int32 }

func (*replayRows) ClaimReplayJob(context.Context, store.ReplayJob, time.Time, time.Time) (bool, error) {
	return true, nil
}

func (r *replayRows) UpdateReplayJob(context.Context, store.ReplayJob) (int64, bool, error) {
	r.updates.Add(1)
	return 1, true, nil
}

func (*replayRows) ReplayJob(context.Context, string, int, string, int64) (store.ReplayJob, bool, error) {
	return store.ReplayJob{}, false, nil
}

// In requests mode the replay beat starts no ticker and is no shared job:
// each tick and each request writes the row of this copy's own shared
// read once replayBeatEvery has passed since its last write, whichever
// copy holds any lease.
func TestReplayBeatInRequestsMode(t *testing.T) {
	t.Parallel()
	rows := &replayRows{}
	var mu sync.Mutex
	now := tickNow
	clock := func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	advance := func(d time.Duration) { mu.Lock(); now = now.Add(d); mu.Unlock() }
	s := &Server{Log: slog.New(slog.DiscardHandler), Now: clock, jobs: map[string]*job{}, ReplayJobs: rows, Background: duework.Requests, TickSecret: "tick-secret-1"}
	testDue(t, s)
	j := &job{ID: "r1", Repo: "acme/app", Days: 7, Started: tickNow, Progress: "Starting"}
	s.jobs[j.ID] = j
	if !s.claimShared(j) {
		t.Fatal("couldn't claim the read")
	}
	stop := s.beat(j)
	if n := rows.updates.Load(); n != 0 {
		t.Fatalf("the beat wrote %d times before any tick", n)
	}
	// Too soon: a tick writes nothing.
	postTick(s, "Bearer tick-secret-1")
	if n := rows.updates.Load(); n != 0 {
		t.Errorf("a tick under %v after the last write wrote %d times, want 0", replayBeatEvery-1, n)
	}
	advance(replayBeatEvery)
	postTick(s, "Bearer tick-secret-1")
	if n := rows.updates.Load(); n != 1 {
		t.Fatalf("a tick replayBeatEvery later wrote the shared row %d times, want 1", n)
	}
	// Written just now: another tick right after writes nothing.
	postTick(s, "Bearer tick-secret-1")
	if n := rows.updates.Load(); n != 1 {
		t.Errorf("a second tick at the same time wrote again (%d writes)", n)
	}
	// A normal request's slice beats too.
	advance(replayBeatEvery)
	h := s.dueSlice(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
	if n := rows.updates.Load(); n != 2 {
		t.Errorf("a request's slice wrote %d times in all, want 2", n)
	}
	stop() // the read ends: its last state is written once more
	if n := rows.updates.Load(); n != 3 {
		t.Errorf("stopping wrote %d times in all, want 3", n)
	}
	advance(replayBeatEvery)
	postTick(s, "Bearer tick-secret-1")
	if n := rows.updates.Load(); n != 3 {
		t.Errorf("a finished read was beaten again (%d writes)", n)
	}
}

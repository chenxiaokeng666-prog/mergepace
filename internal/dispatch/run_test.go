package dispatch

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mergepace/mergepace/internal/integration/secret"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
)

const (
	testKey    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testSecret = "fire-token-s3cret"
	testURL    = "https://hooks.example.com/private/path/start"
)

// fakeStore is the runner's Store in memory.
type fakeStore struct {
	mu        sync.Mutex
	launchers []launcher.Launcher
	starts    []launcher.Start
	runIDs    map[string]string
	details   map[string]string
	locked    map[string]bool
	lockCalls int
	takenOnce bool // AddStart answers ErrStartIDTaken once
	// adding, when set, runs in AddStart before the start is recorded.
	adding func(launcher.Start)
	// addErr, when set, is AddStart's answer.
	addErr error
	// lost makes every lock say it is lost (its connection broke).
	lost bool
	// silent makes every lock say Alive false while Held stays true (its
	// connection died unseen, so the database let the lock go).
	silent    bool
	headCalls [][]string // HeadStarts' heads, per call
}

// fakeLock is a fakeStore lock.
type fakeLock struct {
	f    *fakeStore
	key  string
	once sync.Once
}

func (l *fakeLock) Held() bool {
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	return !l.f.lost && l.f.locked[l.key]
}

func (l *fakeLock) Alive(context.Context) bool {
	l.f.mu.Lock()
	defer l.f.mu.Unlock()
	return !l.f.silent && !l.f.lost && l.f.locked[l.key]
}

func (l *fakeLock) Unlock() {
	l.once.Do(func() {
		l.f.mu.Lock()
		defer l.f.mu.Unlock()
		delete(l.f.locked, l.key)
	})
}

func (f *fakeStore) TryLockRepo(_ context.Context, repo string) (RepoLock, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lockCalls++
	key := strings.ToLower(repo)
	if f.locked == nil {
		f.locked = map[string]bool{}
	}
	if f.locked[key] {
		return nil, false, nil
	}
	f.locked[key] = true
	return &fakeLock{f: f, key: key}, true, nil
}

func (f *fakeStore) HeadStarts(_ context.Context, repo string, heads []string) ([]launcher.Start, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.headCalls = append(f.headCalls, append([]string(nil), heads...))
	var out []launcher.Start
	for _, s := range f.starts {
		if strings.EqualFold(s.Repo, repo) && (s.Rule == string(RuleReview) || s.Rule == string(RuleMerge) || s.Rule == string(RuleCIFailing) || s.Rule == string(RulePlanner)) && slices.Contains(heads, s.Head) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeStore) RepoLaunchers(_ context.Context, repo string) ([]launcher.Launcher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []launcher.Launcher
	for _, l := range f.launchers {
		if strings.EqualFold(l.Repo, repo) {
			out = append(out, l)
		}
	}
	return out, nil
}

func (f *fakeStore) RecentStarts(_ context.Context, repo string, since time.Time) ([]launcher.Start, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []launcher.Start
	for _, s := range f.starts {
		if strings.EqualFold(s.Repo, repo) && !s.At.Before(since) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeStore) AddStart(_ context.Context, s launcher.Start) error {
	if err := s.Validate(); err != nil {
		return err
	}
	if f.adding != nil {
		f.adding(s)
	}
	if f.addErr != nil {
		return f.addErr
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.takenOnce {
		f.takenOnce = false
		return store.ErrStartIDTaken
	}
	for _, o := range f.starts {
		if strings.EqualFold(o.Repo, s.Repo) && o.ID == s.ID {
			return store.ErrStartIDTaken
		}
	}
	f.starts = append(f.starts, s)
	return nil
}

func (f *fakeStore) SetStartOutcome(_ context.Context, repo, startID string, result launcher.Result, runID, detail string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.starts {
		if strings.EqualFold(f.starts[i].Repo, repo) && f.starts[i].ID == startID {
			f.starts[i].Result = result
			if f.runIDs == nil {
				f.runIDs, f.details = map[string]string{}, map[string]string{}
			}
			f.runIDs[startID], f.details[startID] = runID, detail
			return true, nil
		}
	}
	return false, nil
}

// SetStartRetryAt makes fakeStore a RetryStore: the time is kept on the
// start, as the database keeps it.
func (f *fakeStore) SetStartRetryAt(_ context.Context, repo, startID string, until time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.starts {
		if strings.EqualFold(f.starts[i].Repo, repo) && f.starts[i].ID == startID {
			f.starts[i].RetryAt = until
		}
	}
	return nil
}

func (f *fakeStore) find(id string) (launcher.Start, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.starts {
		if s.ID == id {
			return s, true
		}
	}
	return launcher.Start{}, false
}

// made returns the starts the runner made (those not set up by the test).
func (f *fakeStore) made(before int) []launcher.Start {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]launcher.Start(nil), f.starts[before:]...)
}

// testKind is a launcher.Fake that answers per launcher, and notes
// whether each start was already recorded as pending when it was sent.
type testKind struct {
	*launcher.Fake
	st *fakeStore

	mu          sync.Mutex
	outcomes    map[string]launcher.Outcome
	notRecorded []string
}

func (k *testKind) answer(launcherID string, o launcher.Outcome) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.outcomes == nil {
		k.outcomes = map[string]launcher.Outcome{}
	}
	k.outcomes[launcherID] = o
}

func (k *testKind) Start(ctx context.Context, l launcher.Launcher, secret string, req launcher.Request) (launcher.Outcome, error) {
	if s, ok := k.st.find(req.StartID); !ok || s.Result != launcher.ResultPending || s.LauncherID != l.ID {
		k.mu.Lock()
		k.notRecorded = append(k.notRecorded, req.StartID)
		k.mu.Unlock()
	}
	out, err := k.Fake.Start(ctx, l, secret, req)
	k.mu.Lock()
	o, ok := k.outcomes[l.ID]
	k.mu.Unlock()
	if ok && err == nil {
		return o, nil
	}
	return out, err
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type harness struct {
	t      *testing.T
	runner *Runner
	store  *fakeStore
	kind   *testKind
	clock  *clock
	sealer *secret.Sealer
	logs   *syncBuffer
	facts  RepoFacts
	calls  atomic.Int32 // RepoFacts calls
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

var start0 = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

func newHarness(t *testing.T) *harness {
	t.Helper()
	sealer, err := secret.NewSealer(testKey)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{t: t, store: &fakeStore{}, clock: &clock{t: start0}, sealer: sealer, logs: &syncBuffer{}}
	h.kind = &testKind{Fake: &launcher.Fake{}, st: h.store}
	kinds := new(launcher.Registry)
	kinds.Register(h.kind)
	h.runner = &Runner{
		RepoFacts: func(_ context.Context, repo string) (RepoFacts, error) {
			h.calls.Add(1)
			f := h.facts
			f.Repo = repo
			return f, nil
		},
		Store:        h.store,
		Kinds:        kinds,
		Sealer:       sealer,
		Now:          h.clock.Now,
		Log:          slog.New(slog.NewTextHandler(h.logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		startTimeout: time.Minute,
	}
	return h
}

// addLauncher adds a launcher of the fake kind; later ones are newer.
func (h *harness) addLauncher(id, repo string, role launcher.Role) *launcher.Launcher {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	l := launcher.Launcher{ID: id, Repo: repo, Kind: "fake", Role: role, URL: testURL,
		Sealed: h.sealer.Seal(id, testSecret), Created: start0.Add(time.Duration(len(h.store.launchers)) * time.Second)}
	h.store.launchers = append(h.store.launchers, l)
	return &h.store.launchers[len(h.store.launchers)-1]
}

// addStart records a past start that called in and was sent.
func (h *harness) addStart(id, launcherID string, role launcher.Role, ago time.Duration, result launcher.Result) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	at := h.clock.Now().Add(-ago)
	h.store.starts = append(h.store.starts, launcher.Start{ID: id, Repo: "acme/app", LauncherID: launcherID, Role: role,
		Rule: string(RuleNewWork), At: at, CalledIn: at.Add(time.Minute), Result: result})
}

func (h *harness) run() {
	h.t.Helper()
	if err := h.runner.Run(context.Background(), "acme/app"); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) checkLogs() {
	h.t.Helper()
	logs := h.logs.String()
	for _, secret := range []string{testSecret, "/private/path", "hooks.example.com"} {
		if strings.Contains(logs, secret) {
			h.t.Fatalf("the logs contain %q:\n%s", secret, logs)
		}
	}
}

// freeTask makes the facts ask for one new builder: more free tasks than
// the builders started before, so only the launchers decide.
func (h *harness) freeTask() {
	h.facts = RepoFacts{FreeTask: true, FreeTasks: 3, PaceTarget: 3, LastMerge: h.clock.Now().Add(-time.Minute)}
}

func TestRunRecordsTheStartBeforeSending(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.kind.answer("l-builder00001", launcher.Outcome{Result: launcher.ResultSent, RunID: "run-42", Detail: "Started."})
	h.freeTask()
	h.store.takenOnce = true // the first start ID is already used: a new one is made
	h.run()

	calls := h.kind.Calls()
	if len(calls) != 1 {
		t.Fatalf("%d starts sent, want 1", len(calls))
	}
	if len(h.kind.notRecorded) != 0 {
		t.Fatalf("sent before being recorded as pending: %v", h.kind.notRecorded)
	}
	c := calls[0]
	if c.Secret != testSecret {
		t.Fatalf("the connection got secret %q, want the opened one", c.Secret)
	}
	made := h.store.made(0)
	if len(made) != 1 {
		t.Fatalf("starts recorded: %+v", made)
	}
	s := made[0]
	if s.Result != launcher.ResultSent || s.LauncherID != "l-builder00001" || s.Rule != string(RuleNewWork) ||
		s.Role != launcher.RoleBuilder || !s.At.Equal(start0) || s.ID != c.Request.StartID {
		t.Fatalf("start recorded: %+v, request %+v", s, c.Request)
	}
	if h.store.runIDs[s.ID] != "run-42" || h.store.details[s.ID] != "Started." {
		t.Fatalf("outcome: run %q, detail %q", h.store.runIDs[s.ID], h.store.details[s.ID])
	}
	if r := c.Request; r.Repo != "acme/app" || r.Role != launcher.RoleBuilder || !strings.Contains(r.Reason, "free task") {
		t.Fatalf("request: %+v", r)
	}
	logs := h.logs.String()
	for _, want := range []string{"repo=acme/app", "launcher=l-builder00001", "start=" + s.ID, "rule=new_work", "result=sent"} {
		if !strings.Contains(logs, want) {
			t.Errorf("the logs don't name %s:\n%s", want, logs)
		}
	}
	h.checkLogs()
}

// #2370: a Runner with its own NewStartID uses it for every start ID, a
// retry after a taken ID included (the simulator's seeded IDs).
func TestRunUsesItsStartIDHook(t *testing.T) {
	h := newHarness(t)
	n := 0
	h.runner.NewStartID = func() string { n++; return fmt.Sprintf("s-%010x", n) }
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.kind.answer("l-builder00001", launcher.Outcome{Result: launcher.ResultSent})
	h.freeTask()
	h.store.takenOnce = true // the first ID is taken: the hook makes the next
	h.run()

	calls := h.kind.Calls()
	made := h.store.made(0)
	if len(calls) != 1 || len(made) != 1 {
		t.Fatalf("%d sent, %d recorded, want 1 each", len(calls), len(made))
	}
	if want := "s-0000000002"; made[0].ID != want || calls[0].Request.StartID != want {
		t.Fatalf("start ID recorded %q, sent %q, want %q", made[0].ID, calls[0].Request.StartID, want)
	}
	h.checkLogs()
}

func TestRunTimeoutStaysPendingAndIsNotSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.addLauncher("l-reviewer0001", "acme/app", launcher.RoleReviewer)
		h.facts = RepoFacts{WaitingReview: []PRHead{{PR: 7, Head: "abc123"}}}
		h.kind.Hold()
		h.run()
		h.kind.Release()

		made := h.store.made(0)
		if len(made) != 1 || made[0].Result != launcher.ResultPending || made[0].PR != 7 || made[0].Head != "abc123" {
			t.Fatalf("after a timeout: %+v", made)
		}
		if !strings.Contains(h.store.details[made[0].ID], "may have started") {
			t.Fatalf("detail: %q", h.store.details[made[0].ID])
		}
		// The next runs, now and once the call-in window passed, don't send it
		// again.
		h.run()
		h.clock.Add(CallInWindow + time.Minute)
		h.run()
		if n := len(h.kind.Calls()); n != 1 {
			t.Fatalf("%d starts sent, want 1: a timed-out start was sent again", n)
		}
		h.checkLogs()
	})
}

// dbStore is a *store.DB as one runner's Store (TryRepoLock is its
// TryLockRepo), for the tests that read back what a run saved. stop lets
// go of the locks it gave, as a server copy that stops does.
type dbStore struct {
	*store.DB
	mu    sync.Mutex
	locks []RepoLock
}

func (d *dbStore) TryLockRepo(ctx context.Context, repo string) (RepoLock, bool, error) {
	l, ok, err := d.TryRepoLock(ctx, repo)
	if !ok || err != nil {
		return nil, ok, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.locks = append(d.locks, l)
	return l, true, nil
}

func (d *dbStore) stop() {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, l := range d.locks {
		l.Unlock()
	}
	d.locks = nil
}

// testStore is a fresh migrated database (internal/testdb), or skips
// without MERGEPACE_TEST_DATABASE_URL.
func testStore(t *testing.T) *store.DB {
	t.Helper()
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	db, err := store.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	return db
}

func TestRunPicksTheLauncherStartedLongestAgo(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder0000a", "acme/app", launcher.RoleBuilder)
	h.addLauncher("l-builder0000b", "acme/app", launcher.RoleBuilder)
	h.addLauncher("l-builder0000c", "acme/app", launcher.RoleBuilder)
	h.addStart("s-00000000a1", "l-builder0000a", launcher.RoleBuilder, 30*time.Minute, launcher.ResultSent)
	h.addStart("s-00000000b1", "l-builder0000b", launcher.RoleBuilder, 2*time.Hour, launcher.ResultSent)
	h.addStart("s-00000000c1", "l-builder0000c", launcher.RoleBuilder, 50*time.Minute, launcher.ResultSent)
	h.freeTask()
	h.run()
	if made := h.store.made(3); len(made) != 1 || made[0].LauncherID != "l-builder0000b" {
		t.Fatalf("picked: %+v", made)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	// Inside a synctest bubble the sleep is on fake time and returns once
	// every other goroutine is blocked; outside one it is a pause too short
	// to count as a real wait, 50000 tries long.
	for range 50000 {
		if cond() {
			return
		}
		time.Sleep(100 * time.Microsecond)
	}
	t.Fatal("timed out waiting")
}

// waitKicks waits until every kick so far has run and no run is left
// waiting or running (the Loop's runs, which keep their WaitGroup count).
// It is the only way for a test to wait for kicked runs, so tests need no
// sleeps: a kick scheduled after Loop ended adds no count and runs nothing.
func (r *Runner) waitKicks() {
	r.wg.Wait()
}

// A start that keeps calling counts from its newest call (Runner.LastSeen),
// not its first call-in, the only one its record keeps; without it, the
// first call-in stands. Failed and limited starts are left out.
func TestDecideStartsUsesTheNewestCall(t *testing.T) {
	at := time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)
	first, newest := at.Add(time.Minute), at.Add(40*time.Minute)
	starts := []launcher.Start{
		{ID: "s-a", Role: launcher.RoleBuilder, At: at, CalledIn: first, Result: launcher.ResultSent},
		{ID: "s-b", Role: launcher.RoleBuilder, At: at, Result: launcher.ResultSent}, // no call-in recorded yet
		{ID: "s-c", Role: launcher.RoleBuilder, At: at, Result: launcher.ResultFailed},
	}
	seen := map[string]time.Time{"s-a": newest, "s-b": newest}
	got := decideStarts(starts, func(id string) (time.Time, bool) { t, ok := seen[id]; return t, ok })
	if len(got) != 2 || !got[0].LastSeen.Equal(newest) || !got[0].CalledIn || !got[1].LastSeen.Equal(newest) || !got[1].CalledIn {
		t.Fatalf("with the newest calls: %+v", got)
	}
	// An older call than the record's never moves it back.
	seen["s-a"] = at
	if got := decideStarts(starts[:1], func(id string) (time.Time, bool) { t, ok := seen[id]; return t, ok }); !got[0].LastSeen.Equal(first) {
		t.Fatalf("older call: %+v", got)
	}
	got = decideStarts(starts, nil)
	if len(got) != 2 || !got[0].LastSeen.Equal(first) || got[1].CalledIn || !got[1].LastSeen.IsZero() {
		t.Fatalf("without LastSeen: %+v", got)
	}
	r := &Runner{LastSeen: func(repo, id string) (time.Time, bool) { return newest, repo == "acme/app" && id == "s-a" }}
	if at, ok := r.lastSeen("acme/app")("s-a"); !ok || !at.Equal(newest) {
		t.Fatal("Runner.lastSeen doesn't pass the repository")
	}
	if (&Runner{}).lastSeen("acme/app") != nil {
		t.Fatal("no LastSeen: want nil")
	}
}

var (
	_ LevelStore       = (*levelFake)(nil)
	_ LauncherLocker   = (*levelFake)(nil)
	_ SharedLimitStore = (*levelFake)(nil)
)

// SetLauncherBroken makes fakeStore a BrokenStore.
func (f *fakeStore) SetLauncherBroken(_ context.Context, repo, id, reason string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.launchers {
		if f.launchers[i].ID == id && strings.EqualFold(f.launchers[i].Repo, repo) {
			changed := f.launchers[i].Broken != reason
			f.launchers[i].Broken = reason
			return changed, nil
		}
	}
	return false, nil
}

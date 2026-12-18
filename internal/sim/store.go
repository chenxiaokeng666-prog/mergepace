package sim

// What the dispatcher keeps in the database, kept in memory here, with
// every call counted: the simulator's "database queries" are these calls.

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/web"
)

// memStore is dispatch.Store over memory.
type memStore struct {
	queries atomic.Int64

	mu        sync.Mutex
	launchers map[string][]launcher.Launcher // lower-case repo → its launchers
	starts    map[string][]launcher.Start    // lower-case repo → its starts, oldest first
	locks     map[string]bool
	// hostLimits is, per lower-case repo, the starts whose runs reported
	// the code host's API limit (usage end code_host_limit), each with
	// until when its launcher waits.
	hostLimits map[string]map[string]time.Time
	// seen is, per lower-case repo, when tasks were first seen in its
	// ready list (the task_seen events), oldest first.
	seen map[string][]time.Time
}

func newMemStore() *memStore {
	return &memStore{launchers: map[string][]launcher.Launcher{}, starts: map[string][]launcher.Start{}, locks: map[string]bool{},
		hostLimits: map[string]map[string]time.Time{}, seen: map[string][]time.Time{}}
}

// dropLocks lets go of every repository's lock: the locks are held by the
// database connections of the copy that took them, and a stopped copy's
// connections are gone.
func (s *memStore) dropLocks() {
	s.mu.Lock()
	defer s.mu.Unlock()
	clear(s.locks)
}

// addHostLimit is a run's usage report with end code_host_limit.
func (s *memStore) addHostLimit(repo, startID string, until time.Time) {
	s.queries.Add(1)
	k := strings.ToLower(repo)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hostLimits[k] == nil {
		s.hostLimits[k] = map[string]time.Time{}
	}
	s.hostLimits[k][startID] = until
}

// CodeHostLimits is dispatch.Runner.CodeHostLimits: the reports since
// the start of the run's window, as the database gives them.
func (s *memStore) CodeHostLimits(_ context.Context, repo string, since time.Time) (map[string]time.Time, error) {
	s.queries.Add(1)
	k := strings.ToLower(repo)
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]time.Time{}
	for id, until := range s.hostLimits[k] {
		if until.Before(since) {
			delete(s.hostLimits[k], id) // stays bounded
			continue
		}
		out[id] = until
	}
	return out, nil
}

type memLock struct {
	s    *memStore
	repo string
	once sync.Once
}

func (l *memLock) Held() bool { return true }

func (l *memLock) Unlock() {
	l.once.Do(func() {
		l.s.mu.Lock()
		delete(l.s.locks, l.repo)
		l.s.mu.Unlock()
	})
}

func (s *memStore) TryLockRepo(_ context.Context, repo string) (dispatch.RepoLock, bool, error) {
	s.queries.Add(1)
	k := strings.ToLower(repo)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.locks[k] {
		return nil, false, nil
	}
	s.locks[k] = true
	return &memLock{s: s, repo: k}, true, nil
}

func (s *memStore) RepoLaunchers(_ context.Context, repo string) ([]launcher.Launcher, error) {
	s.queries.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]launcher.Launcher(nil), s.launchers[strings.ToLower(repo)]...), nil
}

func (s *memStore) RecentStarts(_ context.Context, repo string, since time.Time) ([]launcher.Start, error) {
	s.queries.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []launcher.Start
	for _, st := range s.starts[strings.ToLower(repo)] {
		if !st.At.Before(since) {
			out = append(out, st)
		}
	}
	return out, nil
}

func (s *memStore) HeadStarts(_ context.Context, repo string, heads []string) ([]launcher.Start, error) {
	s.queries.Add(1)
	want := map[string]bool{}
	for _, h := range heads {
		want[h] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []launcher.Start
	for _, st := range s.starts[strings.ToLower(repo)] {
		if st.Head != "" && want[st.Head] {
			out = append(out, st)
		}
	}
	return out, nil
}

func (s *memStore) AddStart(_ context.Context, st launcher.Start) error {
	s.queries.Add(1)
	k := strings.ToLower(st.Repo)
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, old := range s.starts[k] {
		if old.ID == st.ID {
			return store.ErrStartIDTaken
		}
	}
	s.starts[k] = append(s.starts[k], st)
	// Keep two days: older starts no longer count for anything the
	// dispatcher reads but HeadStarts, and old heads are long merged.
	if list := s.starts[k]; len(list) > 0 && list[0].At.Before(st.At.Add(-48*time.Hour)) {
		i := 0
		for i < len(list) && list[i].At.Before(st.At.Add(-48*time.Hour)) {
			i++
		}
		s.starts[k] = append([]launcher.Start(nil), list[i:]...)
	}
	return nil
}

func (s *memStore) SetStartOutcome(_ context.Context, repo, startID string, result launcher.Result, runID, detail string) (bool, error) {
	s.queries.Add(1)
	k := strings.ToLower(repo)
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.starts[k]
	for i := range list {
		if list[i].ID == startID {
			list[i].Result = result
			return true, nil
		}
	}
	return false, nil
}

// noSealer opens the sim launchers' secrets: they have none.
type noSealer struct{}

func (noSealer) Open(string, []byte) (string, error) { return "", nil }

// simKind is the launcher kind of the fake agents: a start becomes a fake
// agent run, if the repository has a free agent for that role.
type simKind struct{ sim *runState }

const kindName = "sim"

func (simKind) Name() string          { return kindName }
func (simKind) CheckURL(string) error { return nil }
func (simKind) PastedSecret() bool    { return true }
func (simKind) HourlyLimit() int      { return 0 }
func (k simKind) KindFor(name string) (launcher.Kind, bool) {
	switch name {
	case kindName:
		return k, true
	case launcher.KindWorker:
		return workerKind(k), true
	}
	return nil, false
}

// workerKind is the waiting workers' launcher kind (Config.Workers): a
// start goes to a free worker key of its role, and the kind says when
// every key is held for the code host's limits, as the server's does
// (launcher.HostHeld).
type workerKind struct{ sim *runState }

var _ launcher.HostHeld = workerKind{}

func (workerKind) Name() string          { return launcher.KindWorker }
func (workerKind) CheckURL(string) error { return nil }
func (workerKind) PastedSecret() bool    { return false }
func (workerKind) HourlyLimit() int      { return 0 }

func (k workerKind) Available(repo string, role launcher.Role, _ string) bool {
	k.sim.mu.Lock()
	defer k.sim.mu.Unlock()
	return k.sim.freeWorker(repo, role, k.sim.clock.now()) != nil
}

func (k workerKind) HeldUntil(repo string, role launcher.Role, _ string) (time.Time, bool) {
	k.sim.mu.Lock()
	defer k.sim.mu.Unlock()
	return k.sim.heldWorkers(repo, role, k.sim.clock.now())
}

func (k workerKind) Start(_ context.Context, l launcher.Launcher, _ string, req launcher.Request) (launcher.Outcome, error) {
	if !k.sim.startAgent(req) {
		return launcher.Outcome{Result: launcher.ResultFailed, Detail: "No worker serving it was waiting."}, nil
	}
	return launcher.Outcome{Result: launcher.ResultSent, RunID: req.StartID}, nil
}

func (k simKind) Start(_ context.Context, l launcher.Launcher, _ string, req launcher.Request) (launcher.Outcome, error) {
	if !k.sim.startAgent(req) {
		return launcher.Outcome{Result: launcher.ResultLimited, RetryAfter: time.Minute, Detail: "Every agent of this repository is busy."}, nil
	}
	return launcher.Outcome{Result: launcher.ResultSent, RunID: req.StartID}, nil
}

// addSeen saves that tasks were first seen in repo's ready list at at.
func (s *memStore) addSeen(repo string, at time.Time) {
	s.queries.Add(1)
	k := strings.ToLower(repo)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen[k] = append(s.seen[k], at)
}

// TaskSeenTimes is store.DB.TaskSeenTimes.
func (s *memStore) TaskSeenTimes(_ context.Context, repo string, from, to time.Time) ([]time.Time, error) {
	s.queries.Add(1)
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []time.Time
	for _, at := range s.seen[strings.ToLower(repo)] {
		if !at.Before(from) && !at.After(to) {
			out = append(out, at)
		}
	}
	return out, nil
}

// plannerStore is the launcher store the server reads (web.LauncherStore)
// when a run has a planner: the starts, launchers and saved task_seen times
// are the run's memStore; the dispatcher keeps the starts, so what only the
// pages and the call-in worker write (pauses, tiers, call-ins) is left out.
type plannerStore struct{ m *memStore }

var _ web.LauncherStore = plannerStore{}

func (p plannerStore) RepoLaunchers(ctx context.Context, repo string) ([]launcher.Launcher, error) {
	return p.m.RepoLaunchers(ctx, repo)
}

func (p plannerStore) RecentStarts(ctx context.Context, repo string, since time.Time) ([]launcher.Start, error) {
	return p.m.RecentStarts(ctx, repo, since)
}

func (p plannerStore) AddStart(ctx context.Context, st launcher.Start) error {
	return p.m.AddStart(ctx, st)
}

func (p plannerStore) SetStartOutcome(ctx context.Context, repo, startID string, result launcher.Result, runID, detail string) (bool, error) {
	return p.m.SetStartOutcome(ctx, repo, startID, result, runID, detail)
}

func (p plannerStore) TaskSeenTimes(ctx context.Context, repo string, from, to time.Time) ([]time.Time, error) {
	return p.m.TaskSeenTimes(ctx, repo, from, to)
}

func (plannerStore) SaveLauncher(context.Context, launcher.Launcher) error { return nil }
func (plannerStore) AddLauncher(context.Context, launcher.Launcher) error  { return nil }
func (plannerStore) DeleteLauncher(context.Context, string, string) (bool, error) {
	return false, nil
}
func (plannerStore) SetLauncherBroken(context.Context, string, string, string) (bool, error) {
	return false, nil
}
func (plannerStore) SetLauncherPaused(context.Context, string, string, bool) (bool, error) {
	return false, nil
}
func (plannerStore) SetLauncherTier(context.Context, string, string, string) (bool, error) {
	return false, nil
}
func (plannerStore) SetLauncherRoles(context.Context, string, string, []launcher.Role, []launcher.Role) (bool, error) {
	return false, nil
}
func (plannerStore) MarkCalledInBy(context.Context, string, string, time.Time, string, int64) (bool, error) {
	return false, nil
}
func (plannerStore) MarkStartEnded(context.Context, string, string, time.Time) (bool, error) {
	return false, nil
}
func (plannerStore) StartTier(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}
func (plannerStore) RepoLaunchersByID(context.Context, string, string) ([]launcher.Launcher, error) {
	return nil, nil
}
func (plannerStore) LastStarts(context.Context, string, string, int) ([]launcher.Start, error) {
	return nil, nil
}
func (plannerStore) NoteStartRefused(context.Context, string, string, launcher.Refusal) (bool, error) {
	return false, nil
}

package dispatch

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

// levelFake is fakeStore as a LevelStore: launchers with Repo "acme" and
// a level are the organization's (or a project's) and serve every acme
// repository; a repository's own launchers replace them as a whole
// (launcher.InForce).
type levelFake struct {
	*fakeStore
	sharedCalls atomic.Int32
	// lockMu serializes WithLauncherLock, as the database's lock does;
	// onLock, when set, runs once the lock is held (another repository's
	// start made while this run waited for it); limits are the code host
	// holds SharedCodeHostLimits answers.
	lockMu sync.Mutex
	onLock func()
	locks  atomic.Int32
	limits map[string]time.Time
}

func (f *levelFake) WithLauncherLock(ctx context.Context, id string, fn func(context.Context) error) error {
	f.lockMu.Lock()
	defer f.lockMu.Unlock()
	f.locks.Add(1)
	if f.onLock != nil {
		f.onLock()
	}
	return fn(ctx)
}

func (f *levelFake) SharedCodeHostLimits(_ context.Context, ids []string, _ time.Time) (map[string]time.Time, error) {
	out := map[string]time.Time{}
	for _, id := range ids {
		if until, ok := f.limits[id]; ok {
			out[id] = until
		}
	}
	return out, nil
}

func (f *levelFake) LaunchersInForce(ctx context.Context, repo string) ([]launcher.Launcher, error) {
	own, _ := f.RepoLaunchers(ctx, repo)
	owner, _, _ := strings.Cut(repo, "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	org := launcher.LevelList{Level: launcher.LevelOrg}
	for _, l := range f.launchers {
		if l.Shared() && strings.EqualFold(l.Repo, owner) {
			org.Launchers = append(org.Launchers, l)
		}
	}
	in, _ := launcher.InForce(org, launcher.LevelList{Level: launcher.LevelRepo, Launchers: own})
	return slices.Clone(in), nil
}

func (f *levelFake) SharedStarts(_ context.Context, ids []string, since time.Time) ([]launcher.Start, error) {
	f.sharedCalls.Add(1)
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []launcher.Start
	for _, s := range f.starts {
		if slices.Contains(ids, s.LauncherID) && !s.At.Before(since) {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *levelFake) SetSharedBroken(_ context.Context, id, reason string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.launchers {
		if f.launchers[i].ID == id && f.launchers[i].Shared() && f.launchers[i].Broken != reason {
			f.launchers[i].Broken = reason
			return true, nil
		}
	}
	return false, nil
}

// levelHarness is a harness whose store knows launchers at a level, with
// one organization launcher for acme.
func levelHarness(t *testing.T) (*harness, *levelFake) {
	h := newHarness(t)
	lf := &levelFake{fakeStore: h.store}
	h.runner.Store = lf
	l := h.addLauncher("l-org000000001", "acme", launcher.RoleBuilder)
	l.Level, l.LevelKey, l.Host = launcher.LevelOrg, "host.example:1", "host.example"
	return h, lf
}

// addRepoStart records a past start of repo through launcherID.
func (h *harness) addRepoStart(id, repo, launcherID string, ago time.Duration, result launcher.Result, calledIn bool) {
	h.store.mu.Lock()
	defer h.store.mu.Unlock()
	at := h.clock.Now().Add(-ago)
	s := launcher.Start{ID: id, Repo: repo, LauncherID: launcherID, Role: launcher.RoleBuilder, Rule: string(RuleNewWork), At: at, Result: result}
	if calledIn {
		s.CalledIn = at.Add(time.Minute)
	}
	h.store.starts = append(h.store.starts, s)
}

func (h *harness) runRepo(repo string) {
	h.t.Helper()
	if err := h.runner.Run(context.Background(), repo); err != nil {
		h.t.Fatal(err)
	}
}

func TestRunOrgLauncherServesItsRepositories(t *testing.T) {
	t.Parallel()
	h, _ := levelHarness(t)
	h.freeTask()
	h.runRepo("acme/app")
	h.runRepo("acme/web")
	made := h.store.made(0)
	if len(made) != 2 || made[0].Repo != "acme/app" || made[1].Repo != "acme/web" {
		t.Fatalf("starts: %+v", made)
	}
	for _, s := range made {
		if s.LauncherID != "l-org000000001" {
			t.Fatalf("started through %s, want the organization's connection", s.LauncherID)
		}
	}
	calls := h.kind.Calls()
	if len(calls) != 2 || calls[0].Request.Repo != "acme/app" || calls[1].Request.Repo != "acme/web" {
		t.Fatalf("requests: %+v", calls)
	}
	// Another organization's repository isn't served by it.
	h.runRepo("other/app")
	if n := len(h.store.made(0)); n != 2 {
		t.Fatalf("%d starts, want none for another organization", n-2)
	}
	h.checkLogs()
}

func TestRunOwnLaunchersReplaceTheOrganizations(t *testing.T) {
	t.Parallel()
	h, _ := levelHarness(t)
	h.addLauncher("l-own000000001", "acme/app", launcher.RoleBuilder).Paused = true
	h.freeTask()
	// Its own list is in force as a whole: its only launcher is paused, so
	// nothing starts, and the organization's isn't used instead.
	h.runRepo("acme/app")
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("started with a paused own list: %+v", made)
	}
	h.runRepo("acme/web")
	if made := h.store.made(0); len(made) != 1 || made[0].LauncherID != "l-org000000001" {
		t.Fatalf("starts: %+v", made)
	}
}

func TestRunOrgLauncherSharesItsHourlyLimit(t *testing.T) {
	t.Parallel()
	h, lf := levelHarness(t)
	h.kind.Limit = 4
	// 2 starts in the last hour, in two other repositories: within
	// NearLimit of the limit of 4 for every repository using it.
	h.addRepoStart("s-00000000w1", "acme/web", "l-org000000001", 10*time.Minute, launcher.ResultSent, true)
	h.addRepoStart("s-00000000a1", "acme/api", "l-org000000001", 20*time.Minute, launcher.ResultPending, true)
	h.freeTask()
	h.runRepo("acme/app")
	if made := h.store.made(2); len(made) != 0 {
		t.Fatalf("started past the shared hourly limit: %+v", made)
	}
	if lf.sharedCalls.Load() == 0 {
		t.Fatal("the shared starts weren't read")
	}
	if !strings.Contains(h.logs.String(), "near its hourly limit") {
		t.Fatalf("no reason logged:\n%s", h.logs.String())
	}
	// An hour later they no longer count.
	h.clock.Add(time.Hour)
	h.runRepo("acme/app")
	if made := h.store.made(2); len(made) != 1 {
		t.Fatalf("%d starts after the hour, want 1", len(made))
	}
}

// Another repository starts the shared launcher between this run's read of
// its starts and its own start: the start is checked again under the
// launcher's lock and isn't made past the limit (#3586).
func TestRunOrgLauncherLimitIsRecheckedUnderItsLock(t *testing.T) {
	t.Parallel()
	h, lf := levelHarness(t)
	h.kind.Limit = 3 // with NearLimit, room for one start an hour
	lf.onLock = func() {
		h.addRepoStart("s-00000000w1", "acme/web", "l-org000000001", time.Minute, launcher.ResultPending, false)
		lf.onLock = nil
	}
	h.freeTask()
	h.runRepo("acme/app")
	if made := h.store.made(1); len(made) != 0 {
		t.Fatalf("started past the shared hourly limit: %+v", made)
	}
	if calls := h.kind.Calls(); len(calls) != 0 {
		t.Fatalf("sent %d requests past the limit", len(calls))
	}
	if lf.locks.Load() != 1 {
		t.Fatalf("%d locks taken, want 1", lf.locks.Load())
	}
}

// Two repositories running at once through one shared launcher make one
// start between them when it has room for one.
func TestRunOrgLauncherTwoRepositoriesAtOnce(t *testing.T) {
	t.Parallel()
	h, _ := levelHarness(t)
	h.kind.Limit = 3
	h.freeTask()
	var wg sync.WaitGroup
	for _, repo := range []string{"acme/app", "acme/web"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := h.runner.Run(context.Background(), repo); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(h.kind.Calls()); n != 1 {
		t.Fatalf("%d starts sent, want 1", n)
	}
}

// A code host limit reported by a run of the shared launcher in another
// repository holds it here too (#3586).
func TestRunOrgLauncherSharesTheCodeHostLimit(t *testing.T) {
	t.Parallel()
	h, lf := levelHarness(t)
	h.runner.CodeHostLimits = func(context.Context, string, time.Time) (map[string]time.Time, error) { return nil, nil }
	lf.limits = map[string]time.Time{"l-org000000001": h.clock.Now().Add(30 * time.Minute)}
	h.freeTask()
	h.runRepo("acme/app")
	if made := h.store.made(0); len(made) != 0 {
		t.Fatalf("started while the shared connection waits for the code host's limit: %+v", made)
	}
	// Past the reset it starts again.
	h.clock.Add(31 * time.Minute)
	h.runRepo("acme/app")
	if made := h.store.made(0); len(made) != 1 {
		t.Fatalf("%d starts after the reset, want 1", len(made))
	}
}

func TestRunOrgLauncherSharesA429(t *testing.T) {
	t.Parallel()
	h, _ := levelHarness(t)
	// The launcher answered 429 to another repository's start: it waits
	// for every repository.
	h.addRepoStart("s-00000000w1", "acme/web", "l-org000000001", 5*time.Minute, launcher.ResultLimited, false)
	h.freeTask()
	h.runRepo("acme/app")
	if made := h.store.made(1); len(made) != 0 {
		t.Fatalf("started while the shared connection is limited: %+v", made)
	}
}

func TestRunOrgLauncherKeepsEachRepositorysBudget(t *testing.T) {
	t.Parallel()
	h, _ := levelHarness(t)
	h.freeTask()
	h.facts.DailyStarts = 2
	// acme/web used its 2 starts today through the organization's
	// launcher (hours ago, so the hourly limit doesn't decide).
	h.addRepoStart("s-00000000w1", "acme/web", "l-org000000001", 3*time.Hour, launcher.ResultSent, true)
	h.addRepoStart("s-00000000w2", "acme/web", "l-org000000001", 2*time.Hour, launcher.ResultSent, true)
	h.runRepo("acme/web")
	if made := h.store.made(2); len(made) != 0 {
		t.Fatalf("acme/web started past its own budget: %+v", made)
	}
	// acme/app's budget is its own: it starts.
	h.runRepo("acme/app")
	if made := h.store.made(2); len(made) != 1 || made[0].Repo != "acme/app" {
		t.Fatalf("starts: %+v", made)
	}
}

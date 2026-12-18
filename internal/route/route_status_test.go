package route

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/dispatch"
	"github.com/mergepace/mergepace/internal/lease"
)

// Agents working (#680): runs Mergepace started count while they run, with
// or without a claim, and each run counts once.
func TestRunningAgents(t *testing.T) {
	min := func(n int) time.Duration { return time.Duration(n) * time.Minute }
	reviewer := dispatch.Start{ID: "s-0a0a0a0a0a", Role: dispatch.RoleReviewer, Rule: dispatch.RuleReview, PR: 655,
		At: now.Add(-min(40)), CalledIn: true, LastSeen: now.Add(-min(5))}
	claim := func(agent, task string) lease.Lease {
		return lease.Lease{Repo: "acme/app", Agent: agent, Task: task, Granted: now.Add(-min(20)), Expires: now.Add(time.Hour)}
	}

	t.Run("reviewer seen 5 min ago, no claims", func(t *testing.T) {
		got := RunningAgents(nil, []dispatch.Start{reviewer}, now)
		want := []RunningAgent{{Name: "s-0a0a0a0a0a", StartID: "s-0a0a0a0a0a", Role: RoleReviewer, PR: 655, Since: reviewer.At, State: AgentWorking}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("start never called in is starting, then drops", func(t *testing.T) {
		s := dispatch.Start{ID: "s-0b0b0b0b0b", Role: dispatch.RoleBuilder, Rule: dispatch.RuleNewWork, Task: "#12", At: now.Add(-min(3))}
		got := RunningAgents(nil, []dispatch.Start{s}, now)
		if len(got) != 1 || got[0].State != AgentStarting || got[0].Role != RoleBuilder || got[0].Task != "#12" {
			t.Fatalf("got %+v, want one builder starting on #12", got)
		}
		if got := RunningAgents(nil, []dispatch.Start{s}, s.At.Add(dispatch.CallInWindow)); len(got) != 0 {
			t.Fatalf("after CallInWindow got %+v, want none", got)
		}
	})

	t.Run("reviewer quiet for CallInWindow drops", func(t *testing.T) {
		if got := RunningAgents(nil, []dispatch.Start{reviewer}, reviewer.LastSeen.Add(dispatch.CallInWindow)); len(got) != 0 {
			t.Fatalf("got %+v, want none", got)
		}
	})

	// #2586: a builder run that called in and holds no claim (it gave its
	// claim back, or never took a task) leaves once it hasn't called for
	// dispatch.IdleGrace, not CallInWindow.
	t.Run("builder without a claim quiet for IdleGrace drops", func(t *testing.T) {
		b := dispatch.Start{ID: "s-0e1e1e1e1e", Role: dispatch.RoleBuilder, Rule: dispatch.RuleNewWork,
			At: now.Add(-min(30)), CalledIn: true, LastSeen: now.Add(-min(2))}
		if got := RunningAgents(nil, []dispatch.Start{b}, now); len(got) != 1 || got[0].State != AgentWorking {
			t.Fatalf("called 2 min ago: got %+v, want one builder working", got)
		}
		if got := RunningAgents(nil, []dispatch.Start{b}, b.LastSeen.Add(dispatch.IdleGrace)); len(got) != 0 {
			t.Fatalf("after IdleGrace got %+v, want none", got)
		}
		// Holding a claim, it is counted by the claim however quiet.
		got := RunningAgents([]lease.Lease{claim("octo/builder-s-0e1e1e1e1e", "#12")}, []dispatch.Start{b}, b.LastSeen.Add(dispatch.IdleGrace))
		if len(got) != 1 || got[0].StartID != "s-0e1e1e1e1e" || got[0].Task != "#12" {
			t.Fatalf("with a claim got %+v, want the builder on #12", got)
		}
	})

	t.Run("claim and its own start count once", func(t *testing.T) {
		fixer := dispatch.Start{ID: "s-0c0c0c0c0c", Role: dispatch.RoleBuilder, Rule: dispatch.RuleChanges, PR: 77,
			At: now.Add(-min(25)), CalledIn: true, LastSeen: now.Add(-min(24))}
		got := RunningAgents([]lease.Lease{claim("octo/builder-s-0C0C0C0C0C", "#70")}, []dispatch.Start{fixer}, now)
		want := []RunningAgent{{Name: "octo/builder-s-0C0C0C0C0C", StartID: "s-0c0c0c0c0c", Role: RoleFixer, Task: "#70", PR: 77,
			Since: fixer.At, State: AgentWorking}}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	})

	t.Run("claim without a start counts", func(t *testing.T) {
		got := RunningAgents([]lease.Lease{claim("octo/me", "#5"), claim("octo/me", "#6")}, []dispatch.Start{reviewer}, now)
		if len(got) != 2 || got[0].Role != RoleReviewer || got[1].Name != "octo/me" || got[1].State != AgentWorking {
			t.Fatalf("got %+v, want the reviewer, then octo/me once", got)
		}
	})

	t.Run("other roles don't count", func(t *testing.T) {
		other := dispatch.Start{ID: "s-0d0d0d0d0d", Role: "planner", At: now}
		if got := RunningAgents(nil, []dispatch.Start{other}, now); len(got) != 0 {
			t.Fatalf("got %+v, want none", got)
		}
	})
}

// Status counts claims for pace; AddStarts changes only what is shown.
func TestStatusAddStartsDisplayOnly(t *testing.T) {
	r := newRouter(t, baseFake())
	r.Now = func() time.Time { return now }
	if _, err := r.Leases.Grant("acme/app", "builder-1", "#99", nil, time.Hour, now); err != nil {
		t.Fatal(err)
	}
	st, err := r.Status(context.Background(), "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if st.Agents != 1 || st.Claims != 1 || len(st.Running) != 1 {
		t.Fatalf("agents %d, claims %d, running %+v: want 1 claim working", st.Agents, st.Claims, st.Running)
	}
	target, reason := st.Target, st.PaceReason
	st.AddStarts([]dispatch.Start{
		{ID: "s-0e0e0e0e0e", Role: dispatch.RoleReviewer, Rule: dispatch.RuleReview, PR: 3, At: now.Add(-time.Minute)},
		{ID: "s-0f0f0f0f0f", Role: dispatch.RoleReviewer, Rule: dispatch.RuleReview, PR: 4, At: now.Add(-time.Hour)},
	}, now)
	if st.Agents != 2 || st.Claims != 1 || st.Target != target || st.PaceReason != reason {
		t.Fatalf("after AddStarts: agents %d, claims %d, target %d (%q); want 2 working, 1 claim, target %d", st.Agents, st.Claims, st.Target, st.PaceReason, target)
	}
}

// While the settings in force can't be read (ConfigFor fails: the
// repository's ID is unknown), the router stops by itself (#1153): no task
// is handed out or claimed, the fix-main task included, and the status
// can't be read; a held claim is still renewed, for the length it was last
// given rather than the server's.
func TestRouterStopsWhileSettingsUnknown(t *testing.T) {
	r := newRouter(t, baseFake())
	r.Config.Leases.TTLMinutes = 120
	ctx := context.Background()
	held, err := r.Leases.Grant("acme/app", "builder-1", "#10", []string{"api/**"}, 45*time.Minute, now.Add(-10*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	unknown := errors.New("ID unknown")
	r.ConfigFor = func(string) (config.Config, error) { return config.Config{}, unknown }
	if _, err := r.Next(ctx, "acme/app", "builder-2"); !errors.Is(err, unknown) {
		t.Errorf("next_task: %v, want the settings error", err)
	}
	for _, task := range []string{"#11", FixMainRef} {
		if _, err := r.Claim(ctx, "acme/app", "builder-2", task, []string{"web/**"}); !errors.Is(err, unknown) {
			t.Errorf("claim %s: %v, want the settings error", task, err)
		}
	}
	// The board is still shown (pace target on the server's settings),
	// and nothing reads the settings error as a git host one.
	if st, err := r.Status(ctx, "acme/app"); err != nil || st.Claims != 1 {
		t.Errorf("status: %+v %v, want the board", st, err)
	}
	var he *HostError
	if _, err := r.Next(ctx, "acme/app", "builder-2"); errors.As(err, &he) {
		t.Errorf("next_task after status: %v, want no git host error", err)
	}
	if _, err := r.Queue(ctx, "acme/app"); !errors.Is(err, unknown) || errors.As(err, &he) {
		t.Errorf("queue: %v, want the settings error, not a git host one", err)
	}
	if _, err := r.TTLFor("acme/app"); !errors.Is(err, unknown) {
		t.Errorf("TTLFor: %v, want the settings error", err)
	}
	if got := r.RenewTTL("acme/app", held); got != 45*time.Minute {
		t.Errorf("renewal: %v, want the claim's own 45m", got)
	}
	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil || res.Status != Assigned || res.Lease == nil || res.Lease.Expires.Sub(now) != 45*time.Minute {
		t.Fatalf("holder asks again: %+v %v; want its claim renewed for 45m", res, err)
	}
	// Once the settings can be read again, the next decision doesn't
	// reuse the board read without them.
	r.ConfigFor = func(string) (config.Config, error) { return r.Config, nil }
	if _, err := r.Next(ctx, "acme/app", "builder-2"); err != nil {
		t.Errorf("next_task once the settings are back: %v", err)
	}
}

// Settings at levels (Effective, #208): their values replace ConfigFor's
// for the settings levels hold; while they haven't been read yet next_task
// waits (settings_unavailable) and hands nothing out, a claim fails with
// the same words, and a held claim is still renewed. Another Effective
// error stops the router as a ConfigFor error does.
func TestRouterEffectiveSettings(t *testing.T) {
	t.Parallel()
	r := newRouter(t, baseFake())
	ctx := context.Background()
	if _, err := r.Leases.Grant("acme/app", "builder-1", "#10", []string{"api/**"}, 45*time.Minute, now.Add(-10*time.Minute)); err != nil {
		t.Fatal(err)
	}
	var seen string
	r.ConfigFor = func(string) (config.Config, error) {
		c := r.Config
		c.Tasks.Label = "saved"
		return c, nil
	}
	r.Effective = func(repo string, cfg config.Config) (config.Config, error) {
		seen = cfg.Tasks.Label
		cfg.Tasks.Label = "from-levels"
		return cfg, nil
	}
	cfg, err := r.ConfigOf("acme/app")
	if err != nil || cfg.Tasks.Label != "from-levels" || seen != "saved" {
		t.Fatalf("ConfigOf: %q %v (Effective saw %q), want the levels' label over the saved settings", cfg.Tasks.Label, err, seen)
	}

	r.Effective = func(string, config.Config) (config.Config, error) {
		return config.Config{}, fmt.Errorf("levels: %w", ErrSettingsUnavailable)
	}
	res, err := r.Next(ctx, "acme/app", "builder-2")
	if err != nil || res.Status != Wait || res.Why != SettingsUnavailable || res.Task != nil || res.Reason != "levels: "+SettingsUnavailableReason {
		t.Fatalf("next_task while unread: %+v %v, want a wait with settings_unavailable", res, err)
	}
	if _, err := r.Claim(ctx, "acme/app", "builder-2", "#11", []string{"web/**"}); !errors.Is(err, ErrSettingsUnavailable) {
		t.Errorf("claim while unread: %v, want ErrSettingsUnavailable", err)
	}
	if res, err := r.Next(ctx, "acme/app", "builder-1"); err != nil || res.Status != Assigned {
		t.Errorf("holder while unread: %+v %v, want its claim renewed", res, err)
	}

	broken := errors.New("can't be used")
	r.Effective = func(string, config.Config) (config.Config, error) { return config.Config{}, broken }
	if _, err := r.Next(ctx, "acme/app", "builder-2"); !errors.Is(err, broken) {
		t.Errorf("next_task with unusable levels: %v, want the error", err)
	}
}

// TestRouterStatusFreshRefusesBoardWithoutSettings: when the settings in
// force can be read before and after the board read but not during it (an
// ID read that flaps), a decision read (Status with Fresh) never returns a
// pace target worked out on the server's settings: it reads again once,
// and errors when the settings still can't be read. A page read still
// shows the board.
func TestRouterStatusFreshRefusesBoardWithoutSettings(t *testing.T) {
	r := newRouter(t, baseFake())
	ctx := context.Background()
	unknown := errors.New("ID unknown")
	own := r.Config
	own.CI.Runners = 7
	// fail decides, call by call, whether ConfigFor can read the settings.
	var mu sync.Mutex
	fail := func(int) bool { return false }
	calls := 0
	r.ConfigFor = func(string) (config.Config, error) {
		mu.Lock()
		defer mu.Unlock()
		calls++
		if fail(calls) {
			return config.Config{}, unknown
		}
		return own, nil
	}
	setFail := func(f func(int) bool) {
		mu.Lock()
		defer mu.Unlock()
		calls, fail = 0, f
	}

	// The settings can't be read, with a board already read without them:
	// Status(Fresh) errors with the settings error, never a HostError.
	setFail(func(int) bool { return true })
	if _, err := r.Status(ctx, "acme/app"); err != nil {
		t.Fatalf("status (page) while unknown: %v", err)
	}
	_, err := r.Status(Fresh(ctx), "acme/app")
	if !errors.Is(err, unknown) {
		t.Fatalf("status (Fresh) while the settings can't be read: %v, want %v", err, unknown)
	}
	var he *HostError
	if errors.As(err, &he) {
		t.Errorf("status (Fresh) settings error is a HostError: %v", err)
	}
	// A page read still shows the board.
	if _, err := r.Status(ctx, "acme/app"); err != nil {
		t.Errorf("status (page) while unknown: %v", err)
	}

	// Flaps: the board read fails to read the settings, the check after it
	// reads them. Status(Fresh) reads again and decides on the repository's
	// own settings.
	r.Invalidate("acme/app")
	setFail(func(n int) bool { return n == 1 })
	if _, err := r.Status(Fresh(ctx), "acme/app"); err != nil {
		t.Fatalf("status (Fresh) after a flap: %v", err)
	}
	if s := r.cachedSnapshot("acme/app"); s == nil || s.signals.Runners != 7 {
		t.Errorf("snapshot after a flap: %+v, want the repository's 7 runners", s)
	}

	// The pace limits can't be read after a good board read: Status(Fresh)
	// errors rather than use the server's.
	setFail(func(int) bool { return false })
	if _, err := r.Status(Fresh(ctx), "acme/app"); err != nil {
		t.Fatalf("status (Fresh): %v", err)
	}
	setFail(func(int) bool { return true })
	if _, err := r.Status(Fresh(ctx), "acme/app"); !errors.Is(err, unknown) {
		t.Errorf("status (Fresh) with unreadable pace limits: %v, want %v", err, unknown)
	}
}

// A page read while the settings can't be read shows the pace target as
// unknown (#1193), never one worked out on the server's settings.
func TestRouterStatusTargetUnknownWithoutSettings(t *testing.T) {
	r := newRouter(t, baseFake())
	ctx := context.Background()
	st, err := r.Status(ctx, "acme/app")
	if err != nil || st.TargetUnknown || st.Target == 0 {
		t.Fatalf("settings read: target %d unknown %v, %v; want a target", st.Target, st.TargetUnknown, err)
	}
	r.ConfigFor = func(string) (config.Config, error) { return config.Config{}, errors.New("ID unknown") }
	r.Invalidate("acme/app")
	st, err = r.Status(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if !st.TargetUnknown || st.Target != 0 || st.PaceReason != targetUnknownReason {
		t.Fatalf("settings unknown: target %d unknown %v (%q); want unknown", st.Target, st.TargetUnknown, st.PaceReason)
	}
}

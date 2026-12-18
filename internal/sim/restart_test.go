package sim

import (
	"context"
	"testing"
	"time"
)

// The no-stall checks through a restart and with two server copies (#3954):
// the same invariants as every run (check.go), with the server stopped and
// started again in the middle of the run, knowing only what the database
// keeps (dbState), and with two copies on that one database. The restart
// scenarios fail when what a copy has to rebuild from saved facts is lost:
// work stands still after it.

// restartConfig is a run with work in every state when the server restarts:
// pull requests waiting for CI, a reviewer, a fixer, and a main that breaks.
func restartConfig() Config {
	cfg := Defaults()
	cfg.Agents, cfg.Repos, cfg.Hours = 4, 2, 4
	cfg.RestartAt = 70 * time.Minute
	cfg.MainRedAt = 3
	cfg.Checks = true
	return cfg
}

func runScenario(t *testing.T, cfg Config) *Report {
	t.Helper()
	rep, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("%v\n%s", err, rep.Text())
	}
	return rep
}

func TestRestartKeepsWorkMoving(t *testing.T) {
	t.Parallel()
	rep := runScenario(t, restartConfig())
	// Work goes on after the restart (a run that stood still would also fail
	// the checks; this keeps the scenario from passing by doing nothing).
	if rep.MergesAfterRestart < 3 {
		t.Errorf("%d merges after the restart, want 3 or more:\n%s", rep.MergesAfterRestart, rep.Text())
	}
	// The merge rules check ran before the restart, and the reconcile at
	// start had it decide again after it (#3611, #3622): it isn't switched
	// off by a run that merges without it.
	if rep.ChecksPosted == 0 || rep.ChecksAfterRestart == 0 {
		t.Errorf("%d checks posted, %d after the restart; want some of each:\n%s", rep.ChecksPosted, rep.ChecksAfterRestart, rep.Text())
	}
}

// A restart at 50 minutes, when a green pull request waits for a reviewer and
// no later event (a review, a push, a finished run) queues the same checks:
// only what the restart rebuilds can give it a merge decision before a
// reviewer starts for it. Three paths do that today: the dispatcher works the
// decision out itself (#3611: prDecision, planDecision), the stuck list
// queues a check for a pull request in flight with no kept decision
// (rebuildDecision, internal/web/repo.go), and the reconcile at start (#3622).
// The run fails when the first two are both reverted.
func TestRestartGreenPullRequestWaitingForAReviewer(t *testing.T) {
	t.Parallel()
	cfg := restartConfig()
	cfg.MainRedAt, cfg.RestartAt = 0, 50*time.Minute
	rep := runScenario(t, cfg)
	if rep.MergesAfterRestart < 1 || rep.ChecksAfterRestart == 0 {
		t.Errorf("%d merges and %d checks after the restart, want some of each:\n%s", rep.MergesAfterRestart, rep.ChecksAfterRestart, rep.Text())
	}
}

func TestTwoCopiesKeepWorkMoving(t *testing.T) {
	t.Parallel()
	cfg := restartConfig()
	cfg.RestartAt, cfg.Copies = 0, 2
	rep := runScenario(t, cfg)
	if rep.Merges < 5 {
		t.Errorf("%d merges with two copies, want 5 or more:\n%s", rep.Merges, rep.Text())
	}
}

func TestTwoCopiesThroughARestart(t *testing.T) {
	t.Parallel()
	cfg := restartConfig()
	cfg.Copies = 2
	rep := runScenario(t, cfg)
	if rep.MergesAfterRestart < 3 {
		t.Errorf("%d merges after the restart, want 3 or more:\n%s", rep.MergesAfterRestart, rep.Text())
	}
}

// A restart while the fixers wait on each other's files (#3847): the waits
// come from saved claims and open pull requests, so they must still end.
func TestRestartWithFixersNeedingEachOthersFiles(t *testing.T) {
	t.Parallel()
	cfg := restartConfig()
	cfg.MainRedAt, cfg.SharedFilePulls, cfg.RestartAt = 0, 2, 20*time.Minute
	runScenario(t, cfg)
}

func TestConfigCheckRestartAndCopies(t *testing.T) {
	t.Parallel()
	for name, mod := range map[string]func(*Config){
		"three copies":      func(c *Config) { c.Copies = 3 },
		"restart after end": func(c *Config) { c.RestartAt = 9 * time.Hour },
		"negative restart":  func(c *Config) { c.RestartAt = -time.Minute },
	} {
		cfg := Defaults()
		cfg.Hours = 1
		mod(&cfg)
		if _, err := Run(context.Background(), cfg); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

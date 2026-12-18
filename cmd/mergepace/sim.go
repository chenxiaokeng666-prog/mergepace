package main

// `mergepace sim`: run the simulator (internal/sim) and print what it
// measured. Docs: docs/simulator.md.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/mergepace/mergepace/internal/sim"
)

func runSim(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return simMain(ctx, args, os.Stdout, os.Stderr)
}

// simRun runs one simulation (sim.Run; tests swap it to see the settings).
var simRun = sim.Run

// simMain parses args, runs one simulation and prints its report to out.
func simMain(ctx context.Context, args []string, out, errOut io.Writer) error {
	d := sim.Defaults()
	fs := flag.NewFlagSet("sim", flag.ContinueOnError)
	fs.SetOutput(errOut)
	agents := fs.Int("agents", d.Agents, "agents that can run at once, spread over the repositories")
	repos := fs.Int("repos", d.Repos, "repositories")
	orgs := fs.Int("orgs", d.Orgs, "owners (installations) the repositories are spread over")
	hours := fs.Float64("hours", d.Hours, "simulated hours (up to 168)")
	step := fs.Duration("step", d.Step, "how far the simulated clock moves each round")
	taskTime := fs.Duration("task-time", d.TaskTime, "how long a builder takes for a task")
	reviewTime := fs.Duration("review-time", d.ReviewTime, "how long a reviewer takes for a review")
	agentFail := fs.Float64("agent-fail", d.FailRate, "share of agent runs that end without their work (0 to 1)")
	perRun := fs.Int("tasks-per-run", d.TasksPerRun, "tasks a builder takes before it stops")
	minAgents := fs.Int("min-agents", d.MinAgents, "each repository's fewest agents: above 1, builders start a minute apart until that many work")
	hostLimitRate := fs.Float64("host-limit-rate", d.HostLimitRate, "share of agent runs stopped by the code host's limit on their own calls (0 to 1)")
	hostLimitReset := fs.Duration("host-limit-reset", d.HostLimitReset, "how long after such a run the code host's limit resets: its launcher waits until then")
	workers := fs.Int("workers", d.Workers, "start agents through waiting workers (mergepace work) instead of launchers: this many worker keys per repository and role (0: launchers)")
	hostLimitAccount := fs.Bool("host-limit-account", d.HostLimitAccount, "with --workers, a run the code host's limit stops holds every worker key of its repository (one account), not only its own")
	ciTime := fs.Duration("ci-time", d.CI.RunTime, "how long one CI run takes")
	runners := fs.Int("runners", d.CI.Runners, "CI runs at once per repository (0: no limit)")
	ciFail := fs.Float64("ci-fail", d.CI.FailRate, "share of pushes whose CI fails until fixed (0 to 1)")
	flaky := fs.Float64("flaky", d.CI.FlakyRate, "share of CI runs that fail and would pass again (0 to 1)")
	hourly := fs.Int("hourly-limit", d.Limits.Hourly, "code host calls an hour per installation (0: no limit)")
	perMinute := fs.Int("writes-per-minute", d.Limits.WritesPerMinute, "code host writes a minute per installation (0: no limit)")
	perHour := fs.Int("writes-per-hour", d.Limits.WritesPerHour, "code host writes an hour per installation (0: no limit)")
	orgAgents := fs.String("org-agents", "", "agents for each organization, as a list, e.g. 1000,5: the first is the noisy one. It replaces --agents, --repos and --orgs, and the report adds a line for each organization")
	orgCalls := fs.Int("org-calls", 0, "calls a minute the first organization may make: it is refused above that, the others keep the server's default (0: the default)")
	seed := fs.Uint64("seed", d.Seed, "random seed: the same seed gives the same run")
	asJSON := fs.Bool("json", false, "print JSON instead of text")
	verbose := fs.Bool("log", false, "print the server's and the dispatcher's log to stderr")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return fmt.Errorf("%w. Run mergepace sim -h for the options", err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q. Run mergepace sim -h for the options", fs.Arg(0))
	}
	// Run treats 0 as "the default" for these: said here, so a 0 typed
	// isn't quietly read as the default.
	if *minAgents < 1 {
		return errors.New("--min-agents must be 1 or more. Run mergepace sim -h for the options")
	}
	if *hostLimitAccount && *workers == 0 {
		return errors.New("--host-limit-account needs --workers, e.g. --workers 2. Run mergepace sim -h for the options")
	}
	if *hostLimitReset <= 0 {
		return errors.New("--host-limit-reset must be more than 0, e.g. 30m. Run mergepace sim -h for the options")
	}
	cfg := d
	cfg.Agents, cfg.Repos, cfg.Orgs, cfg.Hours, cfg.Step = *agents, *repos, *orgs, *hours, *step
	cfg.TaskTime, cfg.ReviewTime, cfg.FailRate, cfg.TasksPerRun = *taskTime, *reviewTime, *agentFail, *perRun
	cfg.MinAgents, cfg.HostLimitRate, cfg.HostLimitReset = *minAgents, *hostLimitRate, *hostLimitReset
	cfg.Workers, cfg.HostLimitAccount = *workers, *hostLimitAccount
	cfg.CI = sim.CI{RunTime: *ciTime, Runners: *runners, FailRate: *ciFail, FlakyRate: *flaky}
	cfg.Limits = sim.HostLimits{Hourly: *hourly, WritesPerMinute: *perMinute, WritesPerHour: *perHour, Concurrent: d.Limits.Concurrent}
	if *orgCalls < 0 {
		return errors.New("--org-calls must be 0 or more, e.g. 10. Run mergepace sim -h for the options")
	}
	if *orgCalls > 0 && *orgAgents == "" {
		return errors.New("--org-calls needs --org-agents, e.g. --org-agents 1000,5. Run mergepace sim -h for the options")
	}
	cfg.OrgCalls = *orgCalls
	if *orgAgents != "" {
		for _, f := range strings.Split(*orgAgents, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(f))
			if err != nil || n < 1 {
				return fmt.Errorf("--org-agents must be numbers of 1 or more, separated by commas, e.g. 1000,5 (got %q). Run mergepace sim -h for the options", *orgAgents)
			}
			cfg.OrgAgents = append(cfg.OrgAgents, n)
		}
	}
	cfg.Seed = *seed
	if *verbose {
		cfg.Log = slog.New(slog.NewTextHandler(errOut, &slog.HandlerOptions{Level: slog.LevelInfo}))
	}
	start := time.Now()
	if !*asJSON {
		if len(cfg.OrgAgents) > 0 {
			fmt.Fprintf(errOut, "… simulating %g hours with agents for %d organization(s)\n", cfg.Hours, len(cfg.OrgAgents))
		} else {
			fmt.Fprintf(errOut, "… simulating %g hours with %d agent(s) on %d repository(ies)\n", cfg.Hours, cfg.Agents, cfg.Repos)
		}
	}
	rep, err := simRun(ctx, cfg)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("stopped after %s, before the simulation finished", time.Since(start).Round(time.Second))
		}
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	_, err = io.WriteString(out, rep.Text())
	return err
}

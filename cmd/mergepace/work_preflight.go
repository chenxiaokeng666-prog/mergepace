package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// A worker whose agent can't call Mergepace's tools (the agent refuses
// them: not in its allowed tools, an untrusted folder, a connector that
// isn't there) takes starts it can do nothing with, and each one costs a
// run (#6579). So before it takes work, and then once a day, the worker
// starts the agent with a one-line task that calls repo_status (read
// only). While that fails it takes no work, says what to allow, and tries
// again. A run's own end is read the same way: a refused Mergepace tool
// there blocks work until the check passes.
const (
	// preflightEvery is how often a passed check is run again.
	preflightEvery = 24 * time.Hour
	// preflightRetry is how often a failed check is run again.
	preflightRetry = 15 * time.Minute
	// preflightRun bounds one check run.
	preflightRun = 3 * time.Minute
	// preflightOK is the word a working agent answers with.
	preflightOK = "MERGEPACE_PREFLIGHT_OK"
)

// preflight is a worker's view of whether its agent can call Mergepace's
// tools, shared by its keys. A nil *preflight always allows.
type preflight struct {
	out   io.Writer
	now   func() time.Time
	sleep func(context.Context, time.Duration) bool
	// probe runs the agent on the check's task and returns the end of its
	// output.
	probe func(ctx context.Context) (tail string, err error)

	mu       sync.Mutex
	passed   bool
	at       time.Time
	blocked  string // what to do, when the last check failed or a run was refused
	checking bool
}

func newPreflight(out io.Writer, probe func(context.Context) (string, error)) *preflight {
	return &preflight{out: out, now: time.Now, sleep: sleepCtx, probe: probe}
}

// allowed says whether the worker may take work now, running the check
// when it is due. Others asking while one runs use the last answer (no
// work until a first check passed).
func (p *preflight) allowed(ctx context.Context) bool {
	if p == nil {
		return true
	}
	p.mu.Lock()
	every := preflightEvery
	if !p.passed {
		every = preflightRetry
	}
	if p.checking || (!p.at.IsZero() && p.now().Sub(p.at) < every) {
		ok := p.passed && p.blocked == ""
		p.mu.Unlock()
		return ok
	}
	p.checking = true
	p.mu.Unlock()

	rctx, cancel := context.WithTimeout(ctx, preflightRun)
	tail, err := p.probe(rctx)
	cancel()
	why := preflightVerdict(tail, err)

	p.mu.Lock()
	defer p.mu.Unlock()
	p.checking = false
	if ctx.Err() != nil {
		return false // stopped mid-check: that says nothing about the agent
	}
	p.at = p.now()
	p.passed = why == ""
	if why != "" && why != p.blocked {
		fmt.Fprintln(p.out, why)
	}
	if why == "" && p.blocked != "" {
		fmt.Fprintln(p.out, "The agent can call Mergepace's tools now: taking work.")
	}
	p.blocked = why
	return p.passed
}

// wait returns when work may be taken (false: ctx ended first).
func (p *preflight) wait(ctx context.Context) bool {
	if p == nil {
		return true
	}
	for !p.allowed(ctx) {
		if ctx.Err() != nil || !p.sleep(ctx, preflightRetry) {
			return false
		}
	}
	return true
}

// refused records that a run's agent was refused Mergepace's tools: no work
// until a check passes. It says what to allow, once per cause.
func (p *preflight) refused(denied []string) {
	why := allowLine(denied)
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.blocked != why {
		fmt.Fprintln(p.out, why)
	}
	p.passed, p.blocked, p.at = false, why, p.now()
}

// mergepaceTools is the tools in denied that are Mergepace's (an MCP tool
// whose server name has "mergepace" in it).
func mergepaceTools(denied []string) []string {
	var out []string
	for _, n := range denied {
		if strings.HasPrefix(n, "mcp__") && strings.Contains(strings.ToLower(n), "mergepace") {
			out = append(out, n)
		}
	}
	return out
}

// toolPrefix is what names all of a connector's tools: mcp__server__tool
// gives mcp__server.
func toolPrefix(tool string) string {
	rest, ok := strings.CutPrefix(tool, "mcp__")
	if !ok {
		return tool
	}
	server, _, _ := strings.Cut(rest, "__")
	return "mcp__" + server
}

// allowLine says, in plain words, what to allow so the agent can call
// Mergepace's tools. denied are the refused tools it knows of (none: the
// agent couldn't reach Mergepace at all).
func allowLine(denied []string) string {
	var prefixes []string
	seen := map[string]bool{}
	for _, n := range denied {
		if p := toolPrefix(n); !seen[p] {
			seen[p] = true
			prefixes = append(prefixes, p)
		}
	}
	if len(prefixes) == 0 {
		return "The agent can't call Mergepace's tools, so this worker takes no work. Check that the agent is connected to Mergepace and that its permissions allow Mergepace's tools (its tool names start mcp__ and name mergepace). The worker checks again every " + preflightRetry.String() + "."
	}
	return fmt.Sprintf("The agent is refused Mergepace's tools (%s), so this worker takes no work. Allow %s in the agent's permission settings (its allowed tools), and trust the folder it runs in if it asks. The worker checks again every %s.",
		strings.Join(denied, ", "), strings.Join(prefixes, ", "), preflightRetry)
}

// preflightVerdict is "" when the check run shows the agent called
// Mergepace's tool, otherwise what to do.
func preflightVerdict(tail string, err error) string {
	last, denied := agentWhy(tail)
	if m := mergepaceTools(denied); len(m) > 0 {
		return allowLine(m)
	}
	if last == "" {
		last = tail
	}
	if strings.Contains(last, preflightOK) && !strings.Contains(last, "PREFLIGHT_FAILED") {
		return ""
	}
	if err != nil {
		return fmt.Sprintf("The check that the agent can call Mergepace's tools ended with an error (%s), so this worker takes no work. The worker checks again every %s.", serverText(err.Error()), preflightRetry)
	}
	return allowLine(nil)
}

// needsRunKey says whether the agent's own arguments set up its own way to
// Mergepace (an MCP config), which may read the run's key (MERGEPACE_TOKEN).
// The check has no start and so no such key: it can't tell a working setup
// from a broken one there, and would keep a working worker from ever taking
// work. Those setups are left to the check after each run (refusedTools).
func (w *workCmd) needsRunKey() bool {
	for _, tier := range w.served() {
		if strings.Contains(w.tierArgs(tier), "--mcp-config") {
			return true
		}
	}
	return false
}

// probeEnv is the check's environment: what a run gets (its address,
// repository, tier and agent name) except the secrets, which belong to a
// start (MERGEPACE_TOKEN, MERGEPACE_START_ID) and never go to a check.
func (w *workCmd) probeEnv(repo string) []string {
	return agentEnv(os.Environ(), map[string]string{
		"MERGEPACE_URL": w.key.Server, "MERGEPACE_TIER": w.top(), "MERGEPACE_REPO": repo, "MERGEPACE_AGENT": w.name,
	})
}

// probe runs the agent once on the check's task and returns the end of its
// output. It runs in a folder made as a start's is (startDir), with a
// run's environment but no run key (probeEnv). So a pass shows that the
// agent's permissions, folder trust and connector let it call Mergepace's
// tools from a start's folder; it doesn't show what a start's own key
// allows (needsRunKey setups skip the check).
func (w *workCmd) probe(ctx context.Context) (string, error) {
	repo := w.repos()
	if len(repo) == 0 || w.adapter() == nil || w.needsRunKey() {
		return preflightOK, nil // nothing to ask about, an agent whose output we can't read, or one that needs a run's key
	}
	dir, err := w.startDir(ctx, repo[0], "preflight")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	prompt := fmt.Sprintf("Call the Mergepace tool repo_status once for %s. It only reads. Do nothing else: change no files and call no other tool. If the call worked, reply with exactly %s. If you can't call it, reply with PREFLIGHT_FAILED and the reason.", repo[0], preflightOK)
	argv, stdin := w.argv(w.top(), prompt)
	tail := &tailBuf{max: failTailMax}
	err = w.run(withDir(ctx, dir), argv, w.probeEnv(repo[0]), stdin, tail)
	return tail.String(), err
}

// refusedTools handles a finished run's output: when the agent was refused
// Mergepace's tools it blocks work and says what to allow, and the run
// counts as one that ended at once (its claim goes back without counting
// as a try).
func (w *workCmd) refusedTools(ctx context.Context, token, tail string) bool {
	_, denied := agentWhy(tail)
	m := mergepaceTools(denied)
	if len(m) == 0 {
		return false
	}
	w.pre.refused(m)
	if w.pre == nil {
		fmt.Fprintln(w.out, allowLine(m))
	}
	if lease := claimOf(ctx); lease != "" && w.claimHeld(ctx, token, lease) {
		w.fastEnd, w.fastLease = true, lease
	}
	return true
}

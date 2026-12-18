package sim

// A flaky test on main (#4622, part 3 of the no-stall checks): the fake CI
// makes a main run fail in named tests and passes the same commit when it
// is run again, as a flaky test does, and later fails in the same tests
// once more. The server's own flaky and quarantine code (internal/route,
// internal/web) works from the facts the code host gives it: the job's
// attempts (check runs, filter=all), the tests a failed attempt names (its
// annotations) and the workflow run's re-run webhook. Nothing here stands
// in for that code: the host only says what happened.

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/route"
)

// FlakyMain makes main's CI flaky (Config.FlakyMain).
type FlakyMain struct {
	// Tests is how many different tests are flaky; 0 is none. They fail in
	// groups on main's 2nd, 3rd … runs (flakyPerRun to a run, as many runs
	// as it takes), each failed run passing when it is run again (the
	// re-run). Past route.QuarantineMax the quarantine list is full.
	Tests int
	// AgainAt is when, from the start of the run, the last group fails
	// once more (on the first main run queued after it), with no re-run:
	// main is red until its next run passes. 0 is right after the groups
	// have passed.
	AgainAt time.Duration
}

// flakyPerRun is how many tests one failed main run names: the most
// tests of one flaky event Mergepace writes issues for.
const flakyPerRun = 5

// flakyAgainFor is how long main's runs go on failing in the last group's
// tests once they fail again, so main stays red for a while unless
// Mergepace leaves the quarantined tests out of it.
const flakyAgainFor = 45 * time.Minute

// flakyTestName is the name of the nth flaky test (from 1).
func flakyTestName(n int) string { return fmt.Sprintf("TestFlaky%02d", n) }

// flakyGroup is the tests the nth group of main runs (from 1) names.
func (c FlakyMain) flakyGroup(n int) []string {
	var out []string
	for i := (n-1)*flakyPerRun + 1; i <= min(n*flakyPerRun, c.Tests); i++ {
		out = append(out, flakyTestName(i))
	}
	return out
}

// groups is how many groups of runs there are.
func (c FlakyMain) groups() int { return (c.Tests + flakyPerRun - 1) / flakyPerRun }

// flakyMain is what the host keeps of one repository's flaky main.
type flakyMain struct {
	learned    []string  // tests that failed, then passed on a re-run of the same commit
	again      bool      // the last group has failed once more
	againAt    time.Time // when that run was queued
	againRun   int64     // its workflow run
	againDone  time.Time // when it finished
	againTests []string  // the tests it names
	againUntil time.Time // main runs queued until then fail in them too
}

// workflowID is the workflow run c is an attempt of.
func (c *ciRun) workflowID() int64 {
	if c.workflow != 0 {
		return c.workflow
	}
	return c.id
}

// flakyMainRunLocked decides how main's nth run goes (h.mu held): a group
// of flaky tests fails (and will pass when run again), or the last group
// fails once more.
func (h *Host) flakyMainRunLocked(r *repo, run *ciRun) {
	cfg := h.flakyCfg
	if cfg.Tests == 0 {
		return
	}
	n := r.mainRuns // the 1st stays green: a main that was never green has no known start of its break
	switch {
	case n >= 2 && n <= cfg.groups()+1:
		run.failing, run.tests, run.rerun = true, cfg.flakyGroup(n-1), true
	case n > cfg.groups()+1 && !r.flaky.again && h.now().Sub(simStart) >= cfg.AgainAt && len(r.flaky.learned) > 0:
		last := cfg.flakyGroup(cfg.groups())
		run.failing, run.tests = true, last
		r.flaky.again, r.flaky.againAt, r.flaky.againRun, r.flaky.againTests = true, h.now(), run.id, last
		r.flaky.againUntil = h.now().Add(flakyAgainFor)
		if cfg.Tests > route.QuarantineMax {
			// The last group doesn't fit the quarantine list: main is red
			// as before, until a fix lands.
			r.mainBroken = true
		}
	case r.flaky.again && cfg.Tests <= route.QuarantineMax && h.now().Before(r.flaky.againUntil):
		// The same tests fail on the commits that follow, so main stays
		// red for a while, as a test that has gone bad does.
		run.failing, run.tests = true, r.flaky.againTests
	}
}

// rerunLocked runs run's commit again, as a person or a CI retry does
// after a failure: the same workflow run, its next attempt, which passes.
func (h *Host) rerunLocked(r *repo, run *ciRun) {
	h.runID++
	r.runs = append(r.runs, &ciRun{id: h.runID, sha: run.sha, branch: run.branch, queued: h.now(), workflow: run.workflowID(),
		attempt: max(run.attempt, 1) + 1, tests: run.tests})
	h.startRunsLocked(r)
}

// mainDoneLocked notes a finished run on main (h.mu held): the passing
// re-run of a flaky run teaches the tests, and says so to the server with
// the webhook of a re-run; the last group's second failure is timed.
func (h *Host) mainDoneLocked(r *repo, run *ciRun) {
	r.mainResultLocked(run.workflowID(), run.failing, run.done)
	if run.attempt > 1 && !run.failing {
		for _, t := range run.tests {
			if !slices.Contains(r.flaky.learned, t) {
				r.flaky.learned = append(r.flaky.learned, t)
			}
		}
		h.noteEventLocked(r, hostEvent{kind: "workflow_run", action: "completed", repo: r.name, branch: "main", sha: run.sha,
			conclude: run.conclude, main: true, run: run.workflowID(), attempt: run.attempt, at: run.queued})
	}
	if r.flaky.again && run.id == r.flaky.againRun {
		r.flaky.againDone = run.done
	}
}

// supersededAttempt says whether a later attempt of run's workflow run
// exists: GitHub lists a workflow run once, as its newest attempt.
func (r *repo) supersededAttempt(run *ciRun) bool {
	if run.attempt == 0 && run.workflow == 0 && !run.rerun {
		return false
	}
	return slices.ContainsFunc(r.runs, func(o *ciRun) bool {
		return o != run && o.workflowID() == run.workflowID() && o.attempt > run.attempt
	})
}

// attemptsJSON is every attempt of the job on sha, oldest first (check
// runs with filter=all).
func (r *repo) attemptsJSON(sha string) []any {
	out := []any{}
	for _, run := range r.runs {
		if run.sha != sha {
			continue
		}
		status, concl := "queued", any(nil)
		switch {
		case !run.done.IsZero():
			status, concl = "completed", run.conclude
		case !run.started.IsZero():
			status = "in_progress"
		}
		started := run.started
		if started.IsZero() {
			started = run.queued
		}
		out = append(out, jsonObj{"id": run.id, "name": "ci", "status": status, "conclusion": concl, "started_at": started,
			"completed_at": nilTime(run.done), "head_sha": run.sha, "app": jsonObj{"id": 15368, "slug": "github-actions"}})
	}
	return out
}

// annotationsJSON is the failure annotations of check run id: one for each
// test its failed attempt names, as a Go test run's output makes them.
func (r *repo) annotationsJSON(id int64) []any {
	out := []any{}
	for _, run := range r.runs {
		if run.id != id || run.done.IsZero() || !run.failing {
			continue
		}
		file := "main_test.go"
		if len(r.files) > 1 {
			file = r.files[1]
		}
		for _, t := range run.tests {
			out = append(out, jsonObj{"annotation_level": "failure", "title": t, "message": "--- FAIL: " + t + " (0.01s)", "path": file})
		}
	}
	return out
}

// flakyOnlyRedLocked says whether main is red only in tests that passed on
// a re-run of the same commit, which a quarantine list can hold (h.mu
// held): Mergepace must not count main red for them.
func (r *repo) flakyOnlyRedLocked() bool {
	if r.redSince.IsZero() || r.mainBroken {
		return false
	}
	for i := len(r.runs) - 1; i >= 0; i-- {
		run := r.runs[i]
		if run.branch != "main" || run.done.IsZero() || run.workflowID() != r.mainDoneID {
			continue
		}
		if !run.failing || len(run.tests) == 0 {
			return false
		}
		for _, t := range run.tests {
			if !slices.Contains(r.flaky.learned, t) || slices.Index(r.flaky.learned, t) >= route.QuarantineMax || !r.flakyIssueOpen(t) {
				return false
			}
		}
		return true
	}
	return false
}

// flakyIssueOpen says whether the flaky test issue of test is open: a test
// counts as quarantined only while it is, and once someone fixes the test
// and closes the issue, a failure of it counts main as red again.
func (r *repo) flakyIssueOpen(test string) bool {
	num := 0
	for n, is := range r.issues {
		if is.Title == route.FlakyIssueTitle(test) && n > num {
			num = n
		}
	}
	return num > 0 && !r.issues[num].Closed
}

// flakyIssueNumber is the number of repo's issue titled for test (0 for
// none), and the time the red run of the last group finished.
func (h *Host) flakyIssueNumber(name, test string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := h.repos[strings.ToLower(name)]
	if r == nil {
		return 0
	}
	n := 0
	for k, is := range r.issues {
		if is.Title == route.FlakyIssueTitle(test) && k > n {
			n = k
		}
	}
	return n
}

// flakyAgain is when the last group's second failure finished on repo's
// main (zero when it hasn't) and the tests it named.
func (h *Host) flakyAgain(name string) (at time.Time, tests []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if r := h.repos[strings.ToLower(name)]; r != nil {
		return r.flaky.againDone, slices.Clone(r.flaky.againTests)
	}
	return time.Time{}, nil
}

// fixMainAfter is how many fix-main pull requests repo had opened at or
// after since.
func (h *Host) fixMainAfter(name string, since time.Time) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	if r := h.repos[strings.ToLower(name)]; r != nil {
		for _, at := range r.fixMainAt {
			if !at.Before(since) {
				n++
			}
		}
	}
	return n
}

// handout is a task next_task gave an agent.
type handout struct {
	at  time.Time
	ref string
}

// FlakyRepo is what the flaky main of one repository came to (Report.Flaky).
type FlakyRepo struct {
	Repo string `json:"repo"`
	// Quarantined is the repository's quarantine list at the end.
	Quarantined []string `json:"quarantined"`
	// AgainTests are the tests the last group failed once more in, and
	// AgainAt when that run finished, as time since the start (0: it
	// hadn't by the end).
	AgainTests []string      `json:"again_tests"`
	AgainAt    time.Duration `json:"again_at"`
	// FixMainAfter is how many fix-main pull requests were opened from
	// the time that run was queued on.
	FixMainAfter int `json:"fix_main_after"`
	// FlakyIssue is the issue of the first of AgainTests (0 when none was
	// opened); IssueHandedOut says when it was first handed out as a task
	// (0: not at all) and NextHandout is the task the first hand-out after
	// the second failure gave (empty when none came).
	FlakyIssue     int           `json:"flaky_issue"`
	IssueHandedOut time.Duration `json:"issue_handed_out"`
	NextHandout    string        `json:"next_handout"`
}

// flakyReport is what each repository's flaky main came to.
func (s *runState) flakyReport() []FlakyRepo {
	if s.cfg.FlakyMain.Tests == 0 {
		return nil
	}
	var out []FlakyRepo
	for _, name := range s.repos {
		f := FlakyRepo{Repo: name, Quarantined: s.db.quarantine.listed(name)}
		done, tests := s.host.flakyAgain(name)
		f.AgainTests = tests
		if !done.IsZero() {
			f.AgainAt = done.Sub(simStart)
			f.FixMainAfter = s.host.fixMainAfter(name, done.Add(-s.cfg.CI.RunTime*2))
		}
		if len(tests) > 0 {
			f.FlakyIssue = s.host.flakyIssueNumber(name, tests[0])
		}
		s.mu.Lock()
		for _, h := range s.handouts[strings.ToLower(name)] {
			if f.FlakyIssue != 0 && h.ref == fmt.Sprintf("#%d", f.FlakyIssue) && f.IssueHandedOut == 0 {
				f.IssueHandedOut = h.at.Sub(simStart)
			}
			if f.NextHandout == "" && !done.IsZero() && h.at.After(done) {
				f.NextHandout = h.ref
			}
		}
		s.mu.Unlock()
		out = append(out, f)
	}
	return out
}

// simIssues is the code host's issue writer for the server (route
// .StatusIssueWriter and route.FlakyIssues), on the fake host's issues. It
// opens each flaky test's issue with the repository's task label, as the
// GitHub adapter does when the label exists.
type simIssues struct {
	h      *Host
	mu     sync.Mutex
	active map[string]time.Time // "repo#n" → when Mergepace opened or wrote on it last
}

var (
	_ route.StatusIssueWriter = (*simIssues)(nil)
	_ route.FlakyIssues       = (*simIssues)(nil)
)

func newSimIssues(h *Host) *simIssues { return &simIssues{h: h, active: map[string]time.Time{}} }

func (w *simIssues) FindTitledIssue(_ context.Context, owner, name, title string) (int, bool, error) {
	w.h.mu.Lock()
	defer w.h.mu.Unlock()
	r := w.h.repos[strings.ToLower(owner+"/"+name)]
	if r == nil {
		return 0, false, nil
	}
	num := 0
	for n, is := range r.issues {
		if is.Title == title && n > num {
			num = n
		}
	}
	if num == 0 {
		return 0, false, nil
	}
	return num, !r.issues[num].Closed, nil
}

func (w *simIssues) OpenIssue(_ context.Context, owner, name, title, body string, labels []string) (int, error) {
	w.h.mu.Lock()
	defer w.h.mu.Unlock()
	r := w.h.repos[strings.ToLower(owner+"/"+name)]
	if r == nil {
		return 0, route.ErrNotAllowed
	}
	n := r.next
	r.next++
	r.issues[n] = &issue{Number: n, Title: title, Body: body, Labels: slices.Clone(labels), Created: w.h.now()}
	w.mu.Lock()
	w.active[fmt.Sprintf("%s/%s#%d", strings.ToLower(owner), name, n)] = w.h.now()
	w.mu.Unlock()
	return n, nil
}

func (w *simIssues) AddComment(_ context.Context, owner, name string, number int, _ string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.active[fmt.Sprintf("%s/%s#%d", strings.ToLower(owner), name, number)] = w.h.now()
	return nil
}

func (w *simIssues) ActiveSince(_ context.Context, owner, name string, number int, since time.Time) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	at, ok := w.active[fmt.Sprintf("%s/%s#%d", strings.ToLower(owner), name, number)]
	return ok && !at.Before(since), nil
}

// The status issue isn't kept in the simulation.
func (w *simIssues) FindIssue(context.Context, string, string, string) (int, bool, string, error) {
	return 0, false, "", nil
}

func (w *simIssues) CreateIssue(context.Context, string, string, string, string) (int, error) {
	return 0, route.ErrNotAllowed
}

func (w *simIssues) EditIssue(context.Context, string, string, int, string, bool) error {
	return route.ErrNotAllowed
}

// simRepoFiles is the repository's own .mergepace.yml for the server:
// flaky.issues on, so flaky tests get issues.
type simRepoFiles struct{ h *Host }

var _ route.RepoFiles = simRepoFiles{}

func (f simRepoFiles) DefaultHead(_ context.Context, owner, name string) (string, string, error) {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	if r := f.h.repos[strings.ToLower(owner+"/"+name)]; r != nil {
		return "main", r.mainSHA, nil
	}
	return "", "", route.ErrNotAllowed
}

func (f simRepoFiles) ReadFile(_ context.Context, _, _, _, path string) ([]byte, bool, error) {
	if path != config.FileName {
		return nil, false, nil
	}
	return []byte(config.FlakyIssuesLines), true, nil
}

// memQuarantine is the database's quarantine list and failed-test facts
// (route.QuarantineStore), kept across a restart and shared by the copies
// as the database keeps them.
type memQuarantine struct {
	mu     sync.Mutex
	list   map[string][]route.QuarantinedTest // by lower-case repository, oldest first
	failed map[string]failedFacts             // "repo#attempt"
}

type failedFacts struct {
	tests []string
	named bool
}

var _ route.QuarantineStore = (*memQuarantine)(nil)

func newMemQuarantine() *memQuarantine {
	return &memQuarantine{list: map[string][]route.QuarantinedTest{}, failed: map[string]failedFacts{}}
}

func (m *memQuarantine) AddQuarantined(_ context.Context, q route.QuarantinedTest, most int) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := strings.ToLower(q.Repo)
	if slices.ContainsFunc(m.list[k], func(o route.QuarantinedTest) bool { return o.Test == q.Test }) {
		return true, nil
	}
	if len(m.list[k]) >= most {
		return false, nil
	}
	m.list[k] = append(m.list[k], q)
	return true, nil
}

func (m *memQuarantine) Quarantined(_ context.Context, repo string, most int) ([]route.QuarantinedTest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.list[strings.ToLower(repo)][:min(most, len(m.list[strings.ToLower(repo)]))]), nil
}

func (m *memQuarantine) SetQuarantineIssue(_ context.Context, repo, test string, issue int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	l := m.list[strings.ToLower(repo)]
	for i := range l {
		if l[i].Test == test {
			l[i].Issue = issue
		}
	}
	return nil
}

func (m *memQuarantine) Unquarantine(_ context.Context, repo, test string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := strings.ToLower(repo)
	m.list[k] = slices.DeleteFunc(m.list[k], func(q route.QuarantinedTest) bool { return q.Test == test })
	return nil
}

func (m *memQuarantine) SaveFailedTests(_ context.Context, repo string, attempt int64, tests []string, named bool, _ time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failed[fmt.Sprintf("%s#%d", strings.ToLower(repo), attempt)] = failedFacts{tests: slices.Clone(tests), named: named}
	return nil
}

func (m *memQuarantine) FailedTests(_ context.Context, repo string, attempt int64) ([]string, bool, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f, ok := m.failed[fmt.Sprintf("%s#%d", strings.ToLower(repo), attempt)]
	return slices.Clone(f.tests), f.named, ok, nil
}

// listed is the tests on repo's quarantine list now.
func (m *memQuarantine) listed(repo string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []string
	for _, q := range m.list[strings.ToLower(repo)] {
		out = append(out, q.Test)
	}
	return out
}

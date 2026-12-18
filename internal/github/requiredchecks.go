package github

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/mergepace/mergepace/internal/listcache"
	"net/url"
)

// anyApp, in requiredCheckApps' answer, is a required check that any
// source may satisfy.
const anyApp int64 = 0

// requiredCheckApps gives the checks required on branch (requiredChecks
// gives only their names) with, per required check, the apps it is pinned
// to: a ruleset's integration_id, classic protection's app_id; anyApp when
// none is set (or GitHub's -1, any source). A name required more than once
// must satisfy each of them (#1754). It reads only what any app that can
// read the repository may: the branch's rules and the branch itself (its
// protection summary). A plan without rulesets counts as no rulesets.
//
// An answer is kept per host, repository and branch for requiredTTL, so
// many merge decisions on one base read it once a minute (#1755); a
// failed read isn't kept. The answer is shared: callers must not change
// it.
func (c *Client) requiredCheckApps(ctx context.Context, owner, name, branch string) (map[string]map[int64]bool, error) {
	key := c.BaseURL + "\x00" + strings.ToLower(owner+"/"+name) + "\x00" + branch
	now := c.now()
	kept := &c.kept().required
	if apps, ok := kept.get(key, now); ok {
		return apps, nil
	}
	out := map[string]map[int64]bool{}
	add := func(check string, app int64) {
		if app < 0 {
			app = anyApp
		}
		if out[check] == nil {
			out[check] = map[int64]bool{}
		}
		out[check][app] = true
	}
	// The plan offers no rulesets (a private repository on GitHub Free
	// answers "Upgrade to GitHub Pro…"), so none can require a check:
	// read branch protection alone (#1869).
	if err := c.requiredRules(ctx, owner, name, branch, add, nil); err != nil && !errors.Is(err, ErrPlan) {
		return nil, err
	}
	if err := c.requiredSummary(ctx, owner, name, branch, true, add); err != nil {
		return nil, err
	}
	kept.put(key, out, now)
	return out, nil
}

// requiredRules adds each check branch's rulesets require, with the app
// it is pinned to (a ruleset's integration_id), reading at most
// requiredRulePages pages of rules: when the last one read is full, a
// rule not read may require more, so it gives errRequiredUnknown. done,
// when set, is asked after each page: true stops the read there (nothing
// read later can change the caller's answer). A plan without rulesets (a
// refusal of the first page) gives ErrPlan.
func (c *Client) requiredRules(ctx context.Context, owner, name, branch string, add func(check string, app int64), done func() bool) error {
	for page := 1; ; page++ {
		var rules []struct {
			Type       string `json:"type"`
			Parameters struct {
				Checks []struct {
					Context       string `json:"context"`
					IntegrationID int64  `json:"integration_id"`
				} `json:"required_status_checks"`
			} `json:"parameters"`
		}
		if err := c.get(ctx, fmt.Sprintf("%s/rules/branches/%s?per_page=100&page=%d", repoPath(owner, name), url.PathEscape(branch), page), &rules); err != nil {
			if page == 1 {
				return planErr(err)
			}
			return err
		}
		for _, r := range rules {
			if r.Type == "required_status_checks" {
				for _, ch := range r.Parameters.Checks {
					add(ch.Context, ch.IntegrationID)
				}
			}
		}
		if done != nil && done() {
			return nil
		}
		if len(rules) < 100 {
			return nil
		}
		if page == requiredRulePages {
			return errRequiredUnknown
		}
	}
}

// requiredSummary adds each check classic branch protection requires, as
// the branch's protection summary shows it (any app that can read the
// repository may read it; the protection settings need Administration).
// A protected branch whose protection isn't shown can't be read:
// errRequiredUnknown. useKept takes a BranchHead answer read within
// requiredTTL (requiredCheckApps, whose own answer is kept as long);
// CheckRequired always reads.
func (c *Client) requiredSummary(ctx context.Context, owner, name, branch string, useKept bool, add func(check string, app int64)) error {
	return c.requiredSummaryFor(ctx, owner, name, branch, useKept, false, add)
}

// requiredSummaryFor is requiredSummary; with everyoneOnly it adds the
// checks only when the protection holds for everyone, admins included
// (enforcement level "everyone"), not when admins are left out.
func (c *Client) requiredSummaryFor(ctx context.Context, owner, name, branch string, useKept, everyoneOnly bool, add func(check string, app int64)) error {
	var b branchAnswer
	ok := false
	if useKept {
		b, ok = c.kept().branches.get(c.BaseURL+"\x00"+strings.ToLower(owner+"/"+name)+"\x00"+branch, c.now())
	}
	if !ok {
		if err := c.get(ctx, repoPath(owner, name)+"/branches/"+url.PathEscape(branch), &b); err != nil {
			return err
		}
	}
	if !b.Protected {
		return nil
	}
	if b.Protection == nil {
		return errRequiredUnknown // protected, but what it requires isn't shown
	}
	if rc := b.Protection.Checks; rc != nil && rc.EnforcementLevel != "off" && (!everyoneOnly || rc.EnforcementLevel == "everyone") {
		addProtected(rc.Contexts, rc.Checks, add)
	}
	return nil
}

// branchAnswer is GitHub's answer about a branch: its head and its
// protection summary.
type branchAnswer struct {
	Commit struct {
		SHA string `json:"sha"`
	} `json:"commit"`
	Protected  bool `json:"protected"`
	Protection *struct {
		Checks *struct {
			EnforcementLevel string           `json:"enforcement_level"`
			Contexts         []string         `json:"contexts"`
			Checks           []protectedCheck `json:"checks"`
		} `json:"required_status_checks"`
	} `json:"protection"`
}

// branchState keeps the branch answers BranchHead read, by host,
// repository and branch, for requiredSummary: a merge decision reads the
// default branch's head (the risky files' tree) and then its protection,
// one answer of GitHub's. Kept for requiredTTL, as long as
// requiredCheckApps keeps what it read from it anyway, so nothing is
// older than before; BranchHead itself always reads. Its zero value is
// ready.
type branchState struct {
	mu sync.Mutex
	m  *listcache.LRU[string, keptBranch]
}

type keptBranch struct {
	answer branchAnswer
	at     time.Time
}

// lru makes the cache on first use (b.mu held). It is grouped by owner
// (alertsOwner), so a full cache gives up its busiest organization's
// oldest answer, never another organization's.
func (b *branchState) lru() *listcache.LRU[string, keptBranch] {
	if b.m == nil {
		b.m = listcache.NewLRU[string, keptBranch](requiredCacheMax, requiredCacheMax, alertsOwner)
	}
	return b.m
}

func (b *branchState) get(key string, now time.Time) (branchAnswer, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	a, ok := b.lru().Get(key)
	if !ok || now.Sub(a.at) >= requiredTTL || now.Before(a.at) {
		return branchAnswer{}, false
	}
	return a.answer, true
}

func (b *branchState) put(key string, a branchAnswer, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lru().Put(key, keptBranch{answer: a, at: now})
}

// addProtected adds each check classic branch protection requires: checks
// lists each with its app; contexts repeats their names, and a name only
// in contexts is required from any source.
func addProtected(contexts []string, checks []protectedCheck, add func(check string, app int64)) {
	listed := map[string]bool{}
	for _, ch := range checks {
		add(ch.Context, ch.AppID)
		listed[ch.Context] = true
	}
	for _, ctxName := range contexts {
		if !listed[ctxName] {
			add(ctxName, anyApp)
		}
	}
}

// Kept answers of requiredCheckApps.
const (
	requiredTTL      = time.Minute
	requiredCacheMax = 1000
)

// kept is what a Client keeps between calls: requiredCheckApps' answers
// and EarlyFailures' cache and budget. Each Client has its own, so two
// Clients never see each other's answers, even at the same BaseURL (tests
// whose servers get the same address in turn). The server makes one
// Client and hands it to everything that calls GitHub (cmd/mergepace's
// serve; the GitHub App's Limits is the same one), so in production every
// caller shares them. Keys still name the host first.
//
// The answers are keyed by host, repository and branch or commit, not by
// credentials: one Client with different tokens (RepoToken) shares them.
// Fine while one server reads with one GitHub App; the git host adapter
// (#349) should key them by credentials too if that changes.
type kept struct {
	required requiredState
	early    earlyState
	commits  commitCache // PullChangesAt's and CommitAccounts' answers (commitcache.go)
	alerts   alertsState // open security alerts per repository (alertcount.go)
	branches branchState // BranchHead's answers, for requiredSummary
}

// kept is c's kept, made on first use under c's own lock.
func (c *Client) kept() *kept {
	c.keptMu.Lock()
	defer c.keptMu.Unlock()
	if c.kp == nil {
		c.kp = &kept{}
	}
	return c.kp
}

// requiredState is the kept answers; its zero value is ready.
type requiredState struct {
	mu sync.Mutex
	m  *listcache.LRU[string, requiredAnswer]
}

type requiredAnswer struct {
	apps map[string]map[int64]bool
	at   time.Time
}

// lru makes the cache on first use (r.mu held), grouped by owner like
// branchState's.
func (r *requiredState) lru() *listcache.LRU[string, requiredAnswer] {
	if r.m == nil {
		r.m = listcache.NewLRU[string, requiredAnswer](requiredCacheMax, requiredCacheMax, alertsOwner)
	}
	return r.m
}

// get gives key's answer while it is fresh.
func (r *requiredState) get(key string, now time.Time) (map[string]map[int64]bool, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.lru().Get(key)
	if !ok || now.Sub(a.at) >= requiredTTL || now.Before(a.at) {
		return nil, false
	}
	return a.apps, true
}

// put keeps apps as key's answer, at most requiredCacheMax answers: when
// full, the busiest organization's least recently used answer goes.
func (r *requiredState) put(key string, apps map[string]map[int64]bool, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lru().Put(key, requiredAnswer{apps, now})
}

// noteStopped keeps, per check name, when its newest stopped check run
// ended; a run with no end time makes it unknown (zero) for good, so no
// status can be shown newer than it (fail closed).
func noteStopped(stoppedAt map[string]time.Time, name string, at time.Time) {
	old, ok := stoppedAt[name]
	switch {
	case ok && old.IsZero():
	case !ok || at.IsZero() || at.After(old):
		stoppedAt[name] = at
	}
}

// passedAnyway drops from stoppedAt each name whose stopped check runs all
// come from apps that also have a passed check run of that name on the same
// commit: a duplicate run of the same workflow, cancelled by a concurrency
// group while its twin passed, doesn't make the commit's CI "stopped"
// (#6574). A name stopped on an app with no passed run of it still counts.
func passedAnyway(stoppedAt map[string]time.Time, stoppedFrom, greenFrom map[string]map[int64]bool) {
	for name, apps := range stoppedFrom {
		passed := greenFrom[name]
		if len(passed) == 0 {
			continue
		}
		all := true
		for app := range apps {
			if !passed[app] {
				all = false
				break
			}
		}
		if all {
			delete(stoppedAt, name)
		}
	}
}

// stoppedSince says whether a stopped check run still counts: one whose
// name has no green commit status made after it ended. A commit status
// is the same check as a check run of its name (CI such as Jenkins may
// post a status named "ci" after a check run of that name was cancelled),
// so a newer green one outweighs the stopped run, as a re-run's would. A
// stopped run with no end time is never outweighed. since is the end of the oldest
// stopped run that still counts, so "stopped for" counts from the cancel.
// Zero when a counting run has no end time (not known: the caller counts
// from when it first saw the stop, never from a guess).
func stoppedSince(stoppedAt, greenStatusAt map[string]time.Time) (stopped bool, since time.Time) {
	unknown := false
	for name, at := range stoppedAt {
		if g, ok := greenStatusAt[name]; ok && !at.IsZero() && g.After(at) {
			continue
		}
		stopped = true
		if at.IsZero() {
			unknown = true
		} else if since.IsZero() || at.Before(since) {
			since = at
		}
	}
	if unknown {
		since = time.Time{}
	}
	return stopped, since
}

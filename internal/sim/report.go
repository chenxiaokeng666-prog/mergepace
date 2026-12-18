package sim

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/wording"
)

// Report is what one simulation measured.
type Report struct {
	Agents  int     `json:"agents"`
	Repos   int     `json:"repos"`
	Hours   float64 `json:"hours"`
	Took    string  `json:"took"` // wall-clock time of the run
	TookSec float64 `json:"took_sec"`

	Merges int `json:"merges"`
	// MergesAfterRestart is how many of them came after Config.RestartAt.
	MergesAfterRestart int `json:"merges_after_restart,omitempty"`
	// ChecksPosted is how many merge rules check results the server posted
	// (Config.Checks), ChecksAfterRestart how many of them came after
	// Config.RestartAt,.
	ChecksPosted       int     `json:"checks_posted,omitempty"`
	ChecksAfterRestart int     `json:"checks_after_restart,omitempty"`
	MergesPerHour      float64 `json:"merges_per_hour"`
	// PullsOpened counts pull requests opened, and PullsOpen those still
	// open at the end.
	PullsOpened int `json:"pulls_opened"`
	PullsOpen   int `json:"pulls_open"`
	// TimeToMerge is from the pull request opened to merged; FromClaim
	// from the builder's start to merged.
	TimeToMerge Spread `json:"time_to_merge"`
	FromClaim   Spread `json:"claim_to_merge"`

	// Waits by cause.
	RunnerWait    Spread         `json:"runner_wait"`     // CI runs queued for a runner
	ReviewerWait  Spread         `json:"reviewer_wait"`   // CI passed → a reviewer started (merged pull requests)
	ReviewToMerge Spread         `json:"review_to_merge"` // reviewer started → merged
	Held          map[string]int `json:"held_minutes"`    // the dispatcher's held reasons → repository-minutes
	HeldCodes     map[string]int `json:"held_codes"`      // the same, by hold code (code_host_limit …)
	NextAnswers   map[string]int `json:"next_answers"`    // next_task answers by status
	Refused       map[string]int `json:"can_merge_refused"`

	// Starts is how many agent runs the dispatcher asked for, and
	// StartsRefused how many of those found no free agent in the repository
	// (answered "limited"; it asks again a minute later).
	Starts        int `json:"starts"`
	StartsRefused int `json:"starts_refused"`
	// MainRedMinutes is how long main's CI was red, added up over the
	// repositories; MainRedLongest the longest stretch in one of them.
	MainRedMinutes float64 `json:"main_red_minutes"`
	MainRedLongest float64 `json:"main_red_longest_minutes"`

	// Flaky is what main's flaky tests came to in each repository
	// (Config.FlakyMain).
	Flaky []FlakyRepo `json:"flaky,omitempty"`

	AgentRuns   map[string]int `json:"agent_runs"` // by role and work
	FailedRuns  int            `json:"failed_runs"`
	HostLimited int            `json:"host_limited_runs"` // of FailedRuns, stopped by the code host's limit
	AgentAPI    int64          `json:"agent_api_calls"`
	Errors      map[string]int `json:"errors,omitempty"`
	UnknownHost map[string]int `json:"unknown_host_calls,omitempty"`

	Installations []Installation `json:"installations"`
	// Orgs is how Mergepace answered each organization's agents; only
	// with Config.OrgAgents.
	Orgs []OrgReport `json:"organizations,omitempty"`

	CPUSec       float64 `json:"cpu_sec"`
	HeapPeakMB   float64 `json:"heap_peak_mb"`
	HeapGrowthMB float64 `json:"heap_growth_mb"`
	SysMB        float64 `json:"sys_mb"`
	DBQueries    int64   `json:"db_queries"`
	DBPerHour    float64 `json:"db_queries_per_hour"`
}

// Repeatable is the report without what the wall clock and the machine
// measured (how long the run took, CPU, memory, answer times): what two
// runs with the same settings and seed give alike.
func (r *Report) Repeatable() Report {
	c := *r
	c.Took, c.TookSec, c.CPUSec, c.HeapPeakMB, c.HeapGrowthMB, c.SysMB = "", 0, 0, 0, 0, 0
	c.Orgs = slices.Clone(r.Orgs)
	for i := range c.Orgs {
		c.Orgs[i].NextP95, c.Orgs[i].CanMergeP95 = 0, 0
	}
	return c
}

// OrgReport is how Mergepace answered one organization's agents. Times
// are wall-clock, in milliseconds, 95th percentile.
type OrgReport struct {
	Org          string  `json:"org"`
	Agents       int     `json:"agents"`
	Calls        int     `json:"calls"`
	Refused      int     `json:"refused"` // answered 429: over its calls a minute
	Waits        int     `json:"waits,omitempty"`
	WaitsRefused int     `json:"waits_refused,omitempty"` // of Waits, answered 429: over its waiting slots
	NextCalls    int     `json:"next_task_calls"`
	NextP95      float64 `json:"next_task_p95_ms"`
	MergeCalls   int     `json:"can_merge_calls"`
	CanMergeP95  float64 `json:"can_merge_p95_ms"`
}

// p95 is the 95th percentile of d in milliseconds (0 for none).
func p95(d []time.Duration) float64 {
	if len(d) == 0 {
		return 0
	}
	c := slices.Clone(d)
	slices.Sort(c)
	return float64(c[(len(c)*95+99)/100-1]) / float64(time.Millisecond)
}

// Installation is Mergepace's calls to the code host for one owner.
type Installation struct {
	Owner string `json:"owner"`
	// Calls are all of Mergepace's calls; PerHour of them a simulated
	// hour; Counted those that counted against the hourly budget (not the
	// 304 answers to conditional reads).
	Calls       int     `json:"calls"`
	PerHour     float64 `json:"calls_per_hour"`
	Counted     int     `json:"counted"`
	NotModified int     `json:"not_modified"`
	Limited     int     `json:"limited"`
	Secondary   int     `json:"secondary_limited"`
	AgentCalls  int     `json:"agent_calls"`
}

// Spread is a set of durations: how many, median, 90th percentile, most.
type Spread struct {
	N      int     `json:"n"`
	Median float64 `json:"median_min"`
	P90    float64 `json:"p90_min"`
	Max    float64 `json:"max_min"`
}

func spread(d []time.Duration) Spread {
	if len(d) == 0 {
		return Spread{}
	}
	sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
	m := func(x time.Duration) float64 { return float64(x.Round(time.Second)) / float64(time.Minute) }
	return Spread{N: len(d), Median: m(d[len(d)/2]), P90: m(d[(len(d)*9)/10]), Max: m(d[len(d)-1])}
}

func (s Spread) String() string {
	if s.N == 0 {
		return "none"
	}
	return fmt.Sprintf("median %s, 90%% %s, longest %s (%d)", mins(s.Median), mins(s.P90), mins(s.Max), s.N)
}

func mins(m float64) string {
	if m >= 120 {
		return fmt.Sprintf("%.1f h", m/60)
	}
	return fmt.Sprintf("%.0f min", m)
}

func (s *runState) report(start, end time.Time, wall, cpu time.Duration, peak, startHeap, sys uint64) *Report {
	hours := end.Sub(start).Hours()
	r := &Report{Agents: s.cfg.Agents, Repos: s.cfg.Repos, Hours: hours, Took: wall.Round(time.Millisecond).String(), TookSec: wall.Seconds(),
		Held: s.held, HeldCodes: s.heldCode, NextAnswers: s.answers, Refused: s.refused, AgentRuns: s.runsBy, FailedRuns: s.failed, HostLimited: s.limited,
		Starts: s.starts, StartsRefused: s.startsNo, AgentAPI: s.apiCalls.Load(), Errors: s.apiErrs, CPUSec: cpu.Seconds(),
		HeapPeakMB: float64(peak) / (1 << 20), SysMB: float64(sys) / (1 << 20), DBQueries: s.store.queries.Load()}
	if peak > startHeap {
		r.HeapGrowthMB = float64(peak-startHeap) / (1 << 20)
	}
	if hours > 0 {
		r.DBPerHour = float64(r.DBQueries) / hours
	}
	for o, n := range s.cfg.OrgAgents {
		name := fmt.Sprintf("org%d", o+1)
		st := s.orgs[name]
		if st == nil {
			st = &orgStats{}
		}
		r.Orgs = append(r.Orgs, OrgReport{Org: name, Agents: n, Calls: st.calls, Refused: st.refused, Waits: st.waits, WaitsRefused: st.waitsRefused,
			NextCalls: len(st.next), NextP95: p95(st.next), MergeCalls: len(st.canMerge), CanMergeP95: p95(st.canMerge)})
	}
	h := s.host
	h.mu.Lock()
	defer h.mu.Unlock()
	var toMerge, fromClaim, revWait, revMerge []time.Duration
	for _, rp := range h.repos {
		for _, p := range rp.pulls {
			r.PullsOpened++
			if p.Merged == nil {
				if p.Closed == nil {
					r.PullsOpen++
				}
				continue
			}
			r.Merges++
			toMerge = append(toMerge, p.Merged.Sub(p.Created))
			t := s.prs[prKey(rp.name, p.Number)]
			if t != nil {
				fromClaim = append(fromClaim, p.Merged.Sub(t.claimed))
				if !t.reviewAt.IsZero() {
					revMerge = append(revMerge, p.Merged.Sub(t.reviewAt))
					// CI passed on the merged head: its run's end.
					if run := latestRun(rp, p.Head); run != nil && !run.done.IsZero() && !t.reviewAt.Before(run.done) {
						revWait = append(revWait, t.reviewAt.Sub(run.done))
					}
				}
			}
		}
	}
	if hours > 0 {
		r.MergesPerHour = float64(r.Merges) / hours
	}
	r.TimeToMerge, r.FromClaim = spread(toMerge), spread(fromClaim)
	r.ReviewerWait, r.ReviewToMerge = spread(revWait), spread(revMerge)
	r.RunnerWait = spread(append([]time.Duration(nil), h.waits...))
	owners := make([]string, 0, len(h.installs))
	for o := range h.installs {
		owners = append(owners, o)
	}
	sort.Strings(owners)
	for _, o := range owners {
		in := h.installs[o]
		row := Installation{Owner: o, Calls: in.calls, Counted: in.calls - in.notModified, NotModified: in.notModified,
			Limited: in.limited, Secondary: in.secondary, AgentCalls: in.agentCalls}
		if hours > 0 {
			row.PerHour = float64(in.calls) / hours
		}
		r.Installations = append(r.Installations, row)
	}
	if len(h.unknown) > 0 {
		r.UnknownHost = map[string]int{}
		for k, v := range h.unknown {
			r.UnknownHost[k] = v
		}
	}
	return r
}

// Text is the report in plain words, as `mergepace sim` prints it.
func (r *Report) Text() string {
	var b strings.Builder
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	p("Simulated %s with %s on %s (took %s).", mins(r.Hours*60), wording.Count(r.Agents, "agent", "agents"), wording.Count(r.Repos, "repository", "repositories"), r.Took)
	p("")
	p("Merges: %d, %.1f an hour (%.2f an hour per repository).", r.Merges, r.MergesPerHour, r.MergesPerHour/float64(max(r.Repos, 1)))
	p("Pull requests opened: %d; still open at the end: %d.", r.PullsOpened, r.PullsOpen)
	p("Time to merge (opened → merged): %s.", r.TimeToMerge)
	p("Builder start → merged: %s.", r.FromClaim)
	p("")
	p("Waits by cause:")
	p("  CI runs waiting for a runner: %s.", r.RunnerWait)
	p("  Pull requests waiting for a reviewer to start (CI passed → started): %s.", r.ReviewerWait)
	p("  Reviewer started → merged: %s.", r.ReviewToMerge)
	if len(r.Held) == 0 {
		p("  The dispatcher held nothing back.")
	} else {
		p("  The dispatcher held work back (repository-minutes):")
		for _, k := range sortedKeys(r.Held) {
			p("    %6d  %s", r.Held[k], k)
		}
	}
	if len(r.NextAnswers) > 0 {
		var parts []string
		for _, k := range sortedKeys(r.NextAnswers) {
			parts = append(parts, fmt.Sprintf("%s %d", k, r.NextAnswers[k]))
		}
		p("  next_task answers: %s.", strings.Join(parts, ", "))
	}
	for _, k := range sortedKeys(r.Refused) {
		p("  can_merge said no %d times: %s", r.Refused[k], k)
	}
	p("  Main's CI was red %s in all (longest stretch in one repository: %s).", mins(r.MainRedMinutes), mins(r.MainRedLongest))
	p("  The dispatcher asked for %d agent runs; %d were refused for no free agent in the repository (it asks again a minute later).", r.Starts, r.StartsRefused)
	p("")
	var runs []string
	for _, k := range sortedKeys(r.AgentRuns) {
		runs = append(runs, fmt.Sprintf("%s %d", k, r.AgentRuns[k]))
	}
	limited := ""
	if r.HostLimited > 0 {
		limited = fmt.Sprintf(" (%d stopped by the code host's limit)", r.HostLimited)
	}
	p("Agent runs: %s; %d ended without their work%s. Agents' calls to Mergepace: %d.", strings.Join(runs, ", "), r.FailedRuns, limited, r.AgentAPI)
	p("")
	p("Code host calls by Mergepace, per installation:")
	for _, in := range r.Installations {
		p("  %s: %.0f an hour (%d in all, %d answered 304 and not counted); %d refused for a limit (%d secondary). Agents' own calls: %d.",
			in.Owner, in.PerHour, in.Calls, in.NotModified, in.Limited, in.Secondary, in.AgentCalls)
	}
	if len(r.Orgs) > 0 {
		p("")
		p("Answers to each organization's agents (wall-clock, 95th percentile):")
		for _, o := range r.Orgs {
			p("  %s (%d agents): %d calls, %d refused for its calls a minute; next_task %.1f ms (%d answers), can_merge %.1f ms (%d answers).",
				o.Org, o.Agents, o.Calls, o.Refused, o.NextP95, o.NextCalls, o.CanMergeP95, o.MergeCalls)
			if o.Waits > 0 {
				p("    %d waits of waiting workers, %d refused for its waiting slots.", o.Waits, o.WaitsRefused)
			}
		}
	}
	p("")
	p("Server: CPU %.1f s, heap at most %.0f MB (grew %.0f MB), memory from the system %.0f MB.", r.CPUSec, r.HeapPeakMB, r.HeapGrowthMB, r.SysMB)
	p("Database queries: %d (%.0f an hour). The simulator keeps the dispatcher's database in memory and counts its calls.", r.DBQueries, r.DBPerHour)
	if len(r.Errors) > 0 {
		p("")
		p("Errors:")
		for _, k := range sortedKeys(r.Errors) {
			p("  %6d  %s", r.Errors[k], k)
		}
	}
	if len(r.UnknownHost) > 0 {
		p("")
		p("Calls the fake code host doesn't serve (answered 404):")
		for _, k := range sortedKeys(r.UnknownHost) {
			p("  %6d  %s", r.UnknownHost[k], k)
		}
	}
	return b.String()
}

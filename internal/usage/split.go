package usage

// Tying each run's usage to tasks, pull requests and reviews
// (docs/design/usage/README.md, "Tying usage to tasks, pull requests and
// reviews", build step U7).

import (
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/launcher"
)

// RoleMerger is the role of a part from a builder run that took no task but
// asked can_merge about pull requests: it merged them.
const RoleMerger = "merger"

// How a part was tied, the design's rules in order.
const (
	RuleNamed     = 1 // a report or snapshot named its task or pull request
	RuleBetween   = 2 // between two snapshots, one task was held
	RuleOtherwise = 3 // the rest: by time held, equally, or did nothing
)

// Part is some of one run's usage, tied to a task, a pull request, or
// nothing (the run did nothing: Task "" and PR 0).
type Part struct {
	Repo string
	Run  string // Run.ID
	// Role is the run's role (RoleBuilder or RoleReviewer), or RoleMerger.
	Role  string
	Task  string
	PR    int
	Usage float64
	Rule  int // RuleNamed, RuleBetween or RuleOtherwise
}

// DidNothing says whether p is usage of a run that touched no task and no
// pull request.
func (p Part) DidNothing() bool { return p.Task == "" && p.PR == 0 }

// Sum is usage added up from runs. A run that is not known adds nothing to
// Usage and counts in NotKnown, so a sum with NotKnown > 0 is not complete
// (estimates leave it out): it is never read as 0.
type Sum struct {
	Usage    float64
	Runs     int // runs whose usage is known that added to it
	NotKnown int // runs tied to it whose usage is not known
}

// Complete says whether every run tied to s reported.
func (s Sum) Complete() bool { return s.NotKnown == 0 }

func (s *Sum) add(o Sum) {
	s.Usage += o.Usage
	s.Runs += o.Runs
	s.NotKnown += o.NotKnown
}

// TaskUsage is one task's builder usage, every round included.
type TaskUsage struct {
	Repo, Task string
	Builder    Sum
}

// PullUsage is one pull request's usage (design rule 4): its task's builder
// usage (every round) plus builder usage naming it, review usage tied to it
// and merger runs tied to it.
type PullUsage struct {
	Repo string
	PR   int
	Task string // the task it was opened for ("" when none)
	// Builder, Review and Merge are each kind of usage tied to it.
	Builder, Review, Merge Sum
	// Rounds is its review rounds: changes-asked parts + 1.
	Rounds int
}

// Total is Builder, Review and Merge added up.
func (p PullUsage) Total() Sum {
	var s Sum
	s.add(p.Builder)
	s.add(p.Review)
	s.add(p.Merge)
	return s
}

// Breakdown is what Split gives: every run's parts, and the sums per task
// and per pull request.
type Breakdown struct {
	Parts []Part
	Tasks []TaskUsage // sorted by repository (ignoring case), then task
	Pulls []PullUsage // sorted by repository (ignoring case), then number
}

// Split ties each run's usage (by w) to tasks, pull requests and reviews
// with the design's rules, in order:
//  1. a report or snapshot that names a task (or else a pull request): the
//     usage since the run's previous report goes there (reports are
//     totals so far, so each one adds what it says beyond the largest
//     before it);
//  2. the usage between two reports goes to the task the run held in
//     between (from its claim events), when it held exactly one;
//  3. the rest: a builder run's across its tasks by the time each was held
//     (equally when no time was held), a reviewer run's equally across
//     the pull requests it asked can_merge about, approved or reviewed
//     (Run.PRs); a builder run that took no task but asked about pull
//     requests is a merger, split equally across them; a run that touched
//     none is one part that did nothing.
//
// Only reports Attribute counts for a run count here (same start ID and
// repository, not ignored, received by now, a repeated report_id once). A
// run that is not known has no parts; it makes every task and pull request
// it touched not complete. Pull requests are those with a part or a
// not-known run tied to them, or opened for a task with one; each gets its
// task (from pr_opened) and its review rounds from evs.
func Split(runs []Run, evs []events.Event, reports []StoredReport, w Weights, now time.Time) Breakdown {
	list := make([]events.Event, 0, len(evs))
	for _, e := range evs {
		if !e.At.After(now) {
			list = append(list, e)
		}
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].At.Before(list[j].At) })
	byReport := reportsByStart(reports, now)

	var b Breakdown
	tasks := map[[2]string]*TaskUsage{}
	pulls := map[pullKey]*PullUsage{}
	repoName := map[string]string{}
	name := func(repo string) string {
		if n, ok := repoName[lower(repo)]; ok {
			return n
		}
		repoName[lower(repo)] = repo
		return repo
	}
	task := func(repo, t string) *TaskUsage {
		k := [2]string{lower(repo), lower(t)}
		if tu := tasks[k]; tu != nil {
			return tu
		}
		tu := &TaskUsage{Repo: name(repo), Task: strings.TrimSpace(t)}
		tasks[k] = tu
		return tu
	}
	pull := func(repo string, pr int) *PullUsage {
		k := pullKey{lower(repo), pr}
		if p := pulls[k]; p != nil {
			return p
		}
		p := &PullUsage{Repo: name(repo), PR: pr}
		pulls[k] = p
		return p
	}

	for _, r := range runs {
		if _, ok := r.Usage(w); !ok {
			for _, t := range r.Tasks {
				task(r.Repo, t).Builder.NotKnown++
			}
			// A builder's pull requests count it through their task.
			for _, pr := range r.PRs {
				p := pull(r.Repo, pr)
				switch {
				case r.Role == RoleReviewer:
					p.Review.NotKnown++
				case len(r.Tasks) == 0:
					p.Merge.NotKnown++
				}
			}
			continue
		}
		var reps []StoredReport
		if r.Start {
			reps = byReport[startKey{lower(r.Repo), lower(r.ID)}]
		}
		parts := splitRun(r, held(r, list), reps, w)
		b.Parts = append(b.Parts, parts...)
		// Each run counts once per task or pull request it adds to.
		seenTask, seenPull := map[string]bool{}, map[partKey]bool{}
		for _, p := range parts {
			switch {
			case p.Task != "":
				tu := task(p.Repo, p.Task)
				tu.Builder.Usage += p.Usage
				if k := lower(p.Task); !seenTask[k] {
					seenTask[k] = true
					tu.Builder.Runs++
				}
			case p.PR != 0:
				pu := pull(p.Repo, p.PR)
				s := &pu.Builder
				switch p.Role {
				case RoleReviewer:
					s = &pu.Review
				case RoleMerger:
					s = &pu.Merge
				}
				s.Usage += p.Usage
				if k := (partKey{role: p.Role, pr: p.PR}); !seenPull[k] {
					seenPull[k] = true
					s.Runs++
				}
			}
		}
	}

	// Tasks to pull requests, and review rounds, from evs.
	opened := map[pullKey]string{}
	asked := map[pullKey]map[string]bool{} // heads a review asked changes on
	phases := map[pullKey]int{}            // times changes_asked began
	last := map[pullKey]string{}           // the last pr_phase
	for _, e := range list {
		if e.PR == 0 {
			continue
		}
		k := pullKey{lower(e.Repo), e.PR}
		switch e.Kind {
		case events.PROpened:
			if t := strings.TrimSpace(e.Task); t != "" && opened[k] == "" {
				opened[k] = t
				name(e.Repo)
			}
		case events.Review:
			verdict, rest, _ := strings.Cut(strings.TrimSpace(e.Detail), " ")
			if verdict == "changes_asked" {
				head, _, _ := strings.Cut(strings.TrimSpace(rest), " ")
				if asked[k] == nil {
					asked[k] = map[string]bool{}
				}
				asked[k][lower(head)] = true
			}
		case events.PRPhase:
			phase, _, _ := strings.Cut(strings.TrimSpace(e.Detail), " ")
			if phase == "changes_asked" && last[k] != phase {
				phases[k]++
			}
			last[k] = phase
		}
	}
	for k, t := range opened {
		if tasks[[2]string{k.repo, lower(t)}] != nil {
			pull(repoName[k.repo], k.pr)
		}
	}
	for k, p := range pulls {
		p.Task = opened[k]
		if p.Task != "" {
			if tu := tasks[[2]string{k.repo, lower(p.Task)}]; tu != nil {
				p.Builder.add(tu.Builder)
			}
		}
		p.Rounds = max(len(asked[k]), phases[k]) + 1
	}

	for _, tu := range tasks {
		b.Tasks = append(b.Tasks, *tu)
	}
	sort.Slice(b.Tasks, func(i, j int) bool {
		x, y := b.Tasks[i], b.Tasks[j]
		if a, c := lower(x.Repo), lower(y.Repo); a != c {
			return a < c
		}
		return lower(x.Task) < lower(y.Task)
	})
	for _, p := range pulls {
		b.Pulls = append(b.Pulls, *p)
	}
	sort.Slice(b.Pulls, func(i, j int) bool {
		x, y := b.Pulls[i], b.Pulls[j]
		if a, c := lower(x.Repo), lower(y.Repo); a != c {
			return a < c
		}
		return x.PR < y.PR
	})
	return b
}

// partKey is what one part of a run is tied to.
type partKey struct {
	role, task string
	pr, rule   int
}

// span is a time a task was held: [from, to).
type span struct{ from, to time.Time }

// holding is one task a run held, and when.
type holding struct {
	task  string
	spans []span
}

// time is how long the task was held in all (overlaps counted once).
func (h holding) time() time.Duration {
	var d time.Duration
	var end time.Time
	for _, s := range h.spans { // sorted by from
		from := s.from
		if from.Before(end) {
			from = end
		}
		if s.to.After(from) {
			d += s.to.Sub(from)
			end = s.to
		}
	}
	return d
}

// during says whether the task was held at some time in (a, b].
func (h holding) during(a, b time.Time) bool {
	for _, s := range h.spans {
		if !s.from.After(b) && s.to.After(a) {
			return true
		}
	}
	return false
}

// held is when start run r held each of its tasks (in r.Tasks' order):
// from each of its claim_granted to the task's next claim end, or to the
// run's end. Only a start's own calls are read (a visit is never known).
func held(r Run, list []events.Event) []holding {
	out := make([]holding, 0, len(r.Tasks))
	at := map[string]int{}
	for _, t := range r.Tasks {
		at[lower(t)] = len(out)
		out = append(out, holding{task: t})
	}
	if !r.Start || len(r.Tasks) == 0 {
		return out
	}
	limit := r.Started.Add(RunLimit)
	for i, g := range list {
		if g.Kind != events.ClaimGranted || !strings.EqualFold(g.Repo, r.Repo) || g.At.Before(r.Started) || g.At.After(limit) {
			continue
		}
		if _, id, ok := launcher.StartIDFromAgent(strings.TrimSpace(g.Agent)); !ok || id != lower(r.ID) {
			continue
		}
		j, ok := at[lower(g.Task)]
		if !ok {
			continue
		}
		to := r.Ended
		for _, e := range list[i+1:] {
			if e.Kind == events.ClaimReleased || e.Kind == events.ClaimExpired || e.Kind == events.ClaimDone {
				if strings.EqualFold(e.Repo, r.Repo) && lower(e.Task) == lower(g.Task) {
					if e.At.Before(to) {
						to = e.At
					}
					break
				}
			}
		}
		if to.Before(g.At) {
			to = g.At
		}
		out[j].spans = append(out[j].spans, span{g.At, to})
	}
	return out
}

// splitRun is the parts of known run r, with its tasks' holdings and its
// counted reports.
func splitRun(r Run, hs []holding, reps []StoredReport, w Weights) []Part {
	var parts []Part
	index := map[partKey]int{}
	add := func(role, task string, pr int, u float64, rule int) {
		if u <= 0 && rule != RuleOtherwise {
			return
		}
		k := partKey{role, lower(task), pr, rule}
		if i, ok := index[k]; ok {
			parts[i].Usage += u
			return
		}
		index[k] = len(parts)
		parts = append(parts, Part{Repo: r.Repo, Run: r.ID, Role: role, Task: task, PR: pr, Usage: u, Rule: rule})
	}

	// Rules 1 and 2, report by report.
	var rest, top float64
	prev := r.Started
	for i, p := range reps { // in order received
		u := Usage(p.Report, w)
		inc := u - top
		if inc <= 0 {
			prev = p.ReceivedAt
			continue
		}
		top = u
		role := r.Role
		switch {
		case strings.TrimSpace(p.Task) != "":
			add(RoleBuilder, strings.TrimSpace(p.Task), 0, inc, RuleNamed)
		case p.PR > 0:
			if role == RoleBuilder && len(r.Tasks) == 0 {
				role = RoleMerger
			}
			add(role, "", p.PR, inc, RuleNamed)
		default:
			var in []holding
			for _, h := range hs {
				if h.during(prev, p.ReceivedAt) {
					in = append(in, h)
				}
			}
			if len(in) == 1 && i > 0 { // the first report has no snapshot before it
				add(RoleBuilder, in[0].task, 0, inc, RuleBetween)
			} else {
				rest += inc
			}
		}
		prev = p.ReceivedAt
	}
	if rest <= 0 && len(parts) > 0 {
		return parts
	}

	// Rule 3: the rest.
	switch {
	case r.Role == RoleBuilder && len(hs) > 0:
		var all time.Duration
		for _, h := range hs {
			all += h.time()
		}
		for _, h := range hs {
			share := 1 / float64(len(hs))
			if all > 0 {
				share = float64(h.time()) / float64(all)
			}
			add(RoleBuilder, h.task, 0, rest*share, RuleOtherwise)
		}
	case len(r.PRs) > 0:
		role := r.Role
		if role != RoleReviewer {
			role = RoleMerger
		}
		for _, pr := range r.PRs {
			add(role, "", pr, rest/float64(len(r.PRs)), RuleOtherwise)
		}
	default:
		add(r.Role, "", 0, rest, RuleOtherwise)
	}
	return parts
}

package route

// Usage estimates handed out with tasks (docs/design/usage/README.md,
// "4. Estimate" and "Learning and accuracy", build step U10). The stats
// worker keeps each repository's estimates up to date (stats.Estimates);
// the router walks the ladder for a task's tier, area and size when it
// hands the task out, and the claim's claim_granted keeps what was shown
// (FixMainDetail, stats.EstimateDetail) so actual vs estimate can be stored
// when the task ends. An estimate is a hint only: nothing is held on it.

import (
	"cmp"
	"context"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/usage"
)

// Estimate is a task's usage estimate as an answer shows it.
type Estimate struct {
	Median     int64  `json:"median"`     // tokens, shown as "about"
	Low        int64  `json:"low"`        // the usual range: 20th percentile
	High       int64  `json:"high"`       // 80th percentile
	Confidence string `json:"confidence"` // good, fair or "a guess"
	Samples    int    `json:"samples"`    // similar finished tasks it comes from (0 for a guess)
	Sentence   string `json:"sentence"`   // in plain words, e.g. "about 120k tokens (usually 80k to 200k, from 14 similar tasks)"
}

// estimateNoun is what the samples of a task's estimate are.
const estimateNoun = "tasks"

// estimateRead is how long reading a repository's estimates may take.
const estimateRead = 5 * time.Second

// keepShown is how many claims' shown estimates are remembered: only from
// a grant to its answer, so a few are plenty.
const keepShown = 1000

// withEstimate adds the estimate of res's claim, when a claim was granted or
// renewed and estimates are kept.
func (r *Router) withEstimate(res Result) Result {
	if res.Status != Assigned || res.Lease == nil {
		return res
	}
	tier := ""
	if res.Task != nil {
		tier = res.Task.Tier
	}
	e, ok := r.claimEstimate(*res.Lease, tier)
	if !ok {
		return res
	}
	res.Estimate = &Estimate{Median: e.Median, Low: e.Low, High: e.High, Confidence: e.Confidence, Samples: e.Samples, Sentence: e.Sentence(estimateNoun)}
	if e.Samples == 0 && e.Confidence != usage.ConfidenceGuess {
		// Read back from claim_granted, which doesn't keep the sample count:
		// don't claim "from 0 similar tasks".
		res.Estimate.Sentence = "about " + usage.Short(e.Median) + " tokens (usually " + usage.Short(e.Low) + " to " + usage.Short(e.High) + ")"
	}
	return res
}

// claimEstimate is the estimate for claim l: the one given with it before
// (its claim_granted's or its answer's, whichever came first), or else the
// one for its task's tier (tier, or the cached task list's, standard when
// neither says) and the area and size of its paths. ok is false when no
// estimates are kept (Estimates nil) or they can't be read just now.
func (r *Router) claimEstimate(l lease.Lease, tier string) (usage.Estimate, bool) {
	if r.Estimates == nil || l.ID == "" {
		return usage.Estimate{}, false
	}
	r.mu.Lock()
	e, ok := r.shown[l.ID]
	r.mu.Unlock()
	if ok {
		return e, true
	}
	if e, ok := r.grantedEstimate(l); ok {
		return e, true // after a restart, an eviction or on another copy: what claim_granted kept
	}
	if tier == "" {
		tier = r.cachedTier(l.Repo, l.Task)
	}
	ctx, cancel := context.WithTimeout(context.Background(), estimateRead)
	defer cancel()
	rows, err := r.Estimates(ctx, l.Repo)
	if err != nil {
		r.logger().Warn("route: couldn't read the usage estimates; the task is handed out without one", "repo", l.Repo, "err", err)
		return usage.Estimate{}, false
	}
	e = pickEstimate(rows, cmp.Or(tier, TierStandard), l.Paths, r.now())
	r.mu.Lock()
	defer r.mu.Unlock()
	if prev, ok := r.shown[l.ID]; ok {
		return prev, true // given meanwhile: keep the first
	}
	if r.shown == nil {
		r.shown = map[string]usage.Estimate{}
	}
	if len(r.shownOrder) >= keepShown {
		delete(r.shown, r.shownOrder[0])
		r.shownOrder = r.shownOrder[1:]
	}
	r.shown[l.ID] = e
	r.shownOrder = append(r.shownOrder, l.ID)
	return e, true
}

// grantedEstimate is the estimate the claim_granted event of claim l kept
// (stats.EstimateDetail) among its repository's newest events: the agent's
// newest grant of the task at or after the claim's own grant, so an earlier
// round's estimate is never taken for this one. ok is false when none kept
// one (or the event isn't there yet, as when the grant itself is being made).
func (r *Router) grantedEstimate(l lease.Lease) (usage.Estimate, bool) {
	if r.Events == nil {
		return usage.Estimate{}, false
	}
	for _, ev := range r.Events.Recent(l.Repo, fixClaimScan) {
		if ev.Kind != events.ClaimGranted || ev.Task != l.Task || ev.Agent != l.Agent || ev.At.Before(l.Granted) {
			continue
		}
		e, _, ok := stats.CutEstimate(ev.Detail)
		return e, ok
	}
	return usage.Estimate{}, false
}

// listedTier is task's tier in repo's cached ready-task list (standard when
// the list leaves it empty); ok is false when the task isn't in the list.
func (r *Router) listedTier(repo, task string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.tasks[strings.ToLower(repo)].tasks {
		if t.Ref == task {
			return cmp.Or(t.Tier, TierStandard), true
		}
	}
	return "", false
}

// cachedTier is task's tier in repo's cached ready-task list; "" when it
// isn't there.
func (r *Router) cachedTier(repo, task string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, t := range r.tasks[strings.ToLower(repo)].tasks {
		if t.Ref == task {
			return t.Tier
		}
	}
	return ""
}

// pickEstimate walks the ladder over a repository's stored estimates for
// a builder task of tier with paths: the same tier, area and size, then
// the same tier and area, then the same tier, then the same project and
// tier, then the same organization and tier; with none, the fixed default
// for the tier (a guess).
func pickEstimate(rows []stats.EstimateRow, tier string, paths []string, now time.Time) usage.Estimate {
	area, size := usage.Area(paths), usage.TaskSize(len(paths))
	for _, g := range []struct {
		group      int
		area, size string
	}{{stats.EstimateBySize, area, size}, {stats.EstimateByArea, area, ""}, {stats.EstimateByTier, "", ""},
		{stats.EstimateByProject, "", ""}, {stats.EstimateByOrg, "", ""}} {
		for _, row := range rows {
			if row.Role == usage.RoleBuilder && row.Tier == tier && row.Group == g.group && row.Area == g.area && row.Size == g.size {
				e := row.Estimate
				e.Group = g.group
				return e
			}
		}
	}
	return usage.EstimateFor(usage.Features{Role: usage.RoleBuilder, Tier: tier}, nil, now)
}

// TaskEstimates is the estimate each of tasks would be handed out with in
// repo, in the same order: the one next_task gives with the claim (same
// ladder, same tier, area and size), read once for the whole list. A task
// whose estimate can't be given has nil, and so does each one when no
// estimates are kept or they can't be read just now.
func (r *Router) TaskEstimates(ctx context.Context, repo string, tasks []Task) []*Estimate {
	out := make([]*Estimate, len(tasks))
	if r.Estimates == nil || len(tasks) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, estimateRead)
	defer cancel()
	rows, err := r.Estimates(ctx, repo)
	if err != nil {
		r.logger().Warn("route: couldn't read the usage estimates; the tasks are listed without one", "repo", repo, "err", err)
		return out
	}
	now := r.now()
	for i, t := range tasks {
		e := pickEstimate(rows, cmp.Or(t.Tier, TierStandard), t.Paths, now)
		out[i] = &Estimate{Median: e.Median, Low: e.Low, High: e.High, Confidence: e.Confidence, Samples: e.Samples, Sentence: e.Sentence(estimateNoun)}
	}
	return out
}

package dispatch

// The runner turns Decide's answer into starts, safely: one run per
// repository at a time (a lock in the database), each start recorded
// before its request is sent, a timeout never retried, and a launcher that
// answered 429 left alone until it may start again. Design:
// docs/design/launch/README.md ("When Mergepace starts an agent", "No
// duplicates", "Budget and limits").

import (
	"cmp"
	"context"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/listcache"
)

// named reports whether this run gave a reason that holds work back: any
// sentence but a notice.
func (h *heldRun) named() bool {
	for why := range h.now {
		if !h.notices[why] {
			return true
		}
	}
	return false
}

// addHold adds h's sentence like add, and notes h for a start_held event
// when it has a code.
func (h *heldRun) addHold(x Hold) {
	h.add(x.Why)
	if x.Reason == HeldBudgetNear {
		if h.notices == nil {
			h.notices = map[string]bool{}
		}
		h.notices[x.Why] = true
	}
	if x.Code == "" && x.Reason == "" {
		return
	}
	if x.Code != "" {
		if h.holds == nil {
			h.holds = map[string]Hold{}
		}
		h.holds[x.Key()] = x
	}
	if h.codes == nil {
		h.codes = map[string]Hold{}
	}
	if _, ok := h.codes[x.Why]; !ok {
		h.codes[x.Why] = x
	}
}

// record writes a start_held event for each hold that wasn't in force after
// the repository's last run, and remembers this run's holds.
func (h *heldRun) record() {
	key := strings.ToLower(h.repo)
	prev := h.remember(key)
	for k, x := range h.holds {
		if prev[k] {
			continue
		}
		h.r.Events.Add(events.Event{At: h.at, Repo: h.repo, Kind: events.StartHeld,
			Agent: string(x.Role), PR: x.PR, Task: x.Task, Detail: string(x.Code)})
	}
}

// remember stores this run's holds and returns the previous run's. The lock
// is released by defer, so a panic can't leave it held.
func (h *heldRun) remember(key string) map[string]bool {
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	holds := heldCache(&h.r.lastHolds)
	prev, _ := holds.Get(key)
	if len(h.holds) == 0 {
		holds.Delete(key)
	} else {
		cur := make(map[string]bool, len(h.holds))
		for k := range h.holds {
			cur[k] = true
		}
		holds.Put(key, cur)
	}
	return prev
}

// HeldReason is one reason work was held back, and when it was first seen
// in a row of runs. Code is the reason's code: the start held back's
// (Hold.Code) when the reason is one, else Hold.Reason (HeldFixMainStalled),
// else empty. Role and Task are what it was about (Hold.Role and
// Hold.Task) and PR its pull request's number (Hold.PR), when known (0:
// not known). Used and Limit are the start budget's numbers, for
// HoldBudget and HeldBudgetNear, and Resets when the hold ends by itself,
// for HoldBudget and HoldCodeHostLimit (Hold's).
type HeldReason struct {
	Why         string
	Since       time.Time
	Code        HoldCode
	Role        Role
	PR          int
	Task        string
	Used, Limit int
	Resets      time.Time
}

// tierOnlyWhy is in the why of a no_launcher hold that only the work's
// tier can't be served (start's "the work needs a strong agent and no
// reviewer launcher of that tier or stronger is working"): launchers of
// other tiers may still start.
const tierOnlyWhy = ": the work needs a "

func (r *Runner) heldLog(repo string) *heldRun {
	prev := func() map[string]time.Time {
		r.mu.Lock()
		defer r.mu.Unlock()
		why, _ := heldCache(&r.lastHeld).Get(strings.ToLower(repo))
		return why
	}()
	return &heldRun{r: r, repo: repo, at: r.now(), prev: prev, now: map[string]time.Time{}}
}

// Held is why work was held back in repo's last dispatcher run, sorted by
// reason, each with when it was first seen in a row of runs; nil when
// nothing was (or the repository hasn't run since the server started, or
// not in the last heldStale: another copy runs it).
// Kept in memory: the next run rebuilds it, each reason from its saved
// start when KeepHolds is set.
func (r *Runner) Held(repo string) []HeldReason {
	r.mu.Lock()
	defer r.mu.Unlock()
	key := strings.ToLower(repo)
	why, _ := heldCache(&r.lastHeld).Get(key)
	ran, _ := heldCache(&r.lastRun).Get(key)
	if len(why) == 0 || r.now().Sub(ran) > heldStale {
		return nil
	}
	codes, _ := heldCache(&r.lastCodes).Get(key)
	out := make([]HeldReason, 0, len(why))
	for w, since := range why {
		c := codes[w]
		out = append(out, HeldReason{Why: w, Since: since, Code: cmp.Or(c.Code, c.Reason), Role: c.Role, PR: c.PR, Task: c.Task,
			Used: c.Used, Limit: c.Limit, Resets: c.Resets})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Why < out[j].Why })
	return out
}

// add logs why work was held, with more attributes.
func (h *heldRun) add(why string, attrs ...any) {
	level := slog.LevelInfo
	if since, ok := h.prev[why]; ok {
		level = slog.LevelDebug
		h.now[why] = since
	} else if _, ok := h.now[why]; !ok {
		h.now[why] = h.at
	}
	h.r.log().Log(context.Background(), level, "dispatch: held", append([]any{"repo", h.repo, "held", why}, attrs...)...)
}

// done remembers this run's reasons for the repository's next run, each
// from its saved start (keep). A run that ended early with an error (ok
// false) saw only part of the picture, so the previous run's reasons stay as
// they were.
func (h *heldRun) done(ctx context.Context, ok bool) {
	if !ok {
		return
	}
	h.record()
	key := strings.ToLower(h.repo)
	h.r.mu.Lock()
	_, ranBefore := heldCache(&h.r.lastRun).Get(key)
	h.r.mu.Unlock()
	// Nothing held now or last time, after this copy's first run of the
	// repository: nothing to save, so no database statement.
	if len(h.now) > 0 || len(h.prev) > 0 || !ranBefore {
		h.keep(ctx)
	}
	h.r.mu.Lock()
	defer h.r.mu.Unlock()
	heldCache(&h.r.lastRun).Put(key, h.at)
	lastHeld, lastCodes := heldCache(&h.r.lastHeld), heldCache(&h.r.lastCodes)
	if len(h.now) == 0 {
		lastHeld.Delete(key)
		lastCodes.Delete(key)
		return
	}
	lastHeld.Put(key, h.now)
	if len(h.codes) == 0 {
		lastCodes.Delete(key)
	} else {
		lastCodes.Put(key, h.codes)
	}
}

// heldCache returns *p, making it first: a cache of at most maxHeldMemory
// repositories that, when full, gives up the oldest entry of the
// organization with the most, never another organization's (#3508). The
// caller holds r.mu, so two callers never make it twice.
func heldCache[V any](p **listcache.LRU[string, V]) *listcache.LRU[string, V] {
	if *p == nil {
		*p = listcache.NewLRU[string, V](maxHeldMemory, maxHeldMemory, repoOwner)
	}
	return *p
}

// keepHoldsWait caps saving a run's holds (Runner.KeepHolds).
const keepHoldsWait = 5 * time.Second

// keep saves this run's reasons (Runner.KeepHolds) and takes each one's
// saved start, so the hold counts from when it first started in any server
// copy, before a restart too. It runs on its own short context (ctx's
// values, not its deadline): the run may have used its time up. A failure
// keeps the starts this copy remembers.
func (h *heldRun) keep(ctx context.Context) {
	if h.r.KeepHolds == nil {
		return
	}
	reasons := make([]string, 0, len(h.now))
	for why := range h.now {
		reasons = append(reasons, why)
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), keepHoldsWait)
	defer cancel()
	saved, err := h.r.KeepHolds(ctx, h.repo, reasons, h.at)
	if err != nil {
		h.r.log().Warn("dispatch: couldn't save when work started being held; counting from this copy's memory", "repo", h.repo, "err", err)
		return
	}
	for why, since := range saved {
		if _, ok := h.now[why]; ok && !since.IsZero() {
			h.now[why] = since
		}
	}
}

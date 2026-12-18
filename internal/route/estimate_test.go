package route

import (
	"cmp"
	"context"
	"errors"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/usage"
)

// estimateRouter is newRouter whose claims' claim_granted Details are made
// as the server makes them (web.Server.ClaimEvent calls FixMainDetail),
// kept by claim ID, and whose estimates are rows (or err).
func estimateRouter(t *testing.T, rows []stats.EstimateRow, err error) (*Router, func(id string) string) {
	t.Helper()
	r := newRouter(t, baseFake())
	var mu sync.Mutex
	details := map[string]string{}
	r.Leases.OnEvent = func(kind string, l lease.Lease) {
		if kind != "granted" {
			return
		}
		detail := ""
		if l.From != "" {
			detail = "from " + l.From
		}
		d := r.FixMainDetail(l, detail)
		mu.Lock()
		details[l.ID] = d
		mu.Unlock()
	}
	r.Estimates = func(context.Context, string) ([]stats.EstimateRow, error) { return rows, err }
	return r, func(id string) string {
		mu.Lock()
		defer mu.Unlock()
		return details[id]
	}
}

// next_task's answer carries the task's estimate, from the most similar
// group kept; its claim_granted keeps the same one, which the stats read
// back and FixBranchIn strips.
func TestNextCarriesTheEstimate(t *testing.T) {
	t.Parallel()
	// #11 is a standard task with 2 paths under web/.
	good := usage.Estimate{Median: 120_000, Low: 80_000, High: 200_000, Samples: 24, Group: 1, Confidence: usage.ConfidenceGood}
	rows := []stats.EstimateRow{
		{Role: "builder", Tier: "standard", Group: stats.EstimateByTier, Estimate: usage.Estimate{Median: 1, Low: 1, High: 1, Samples: 9, Confidence: usage.ConfidenceFair}},
		{Role: "builder", Tier: "standard", Group: stats.EstimateBySize, Area: "web", Size: "2-3", Estimate: good},
		{Role: "builder", Tier: "strong", Group: stats.EstimateBySize, Area: "web", Size: "2-3", Estimate: usage.Estimate{Median: 2, Low: 2, High: 2, Samples: 5, Confidence: usage.ConfidenceFair}},
	}
	r, detail := estimateRouter(t, rows, nil)
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || res.Status != Assigned || res.Task.Ref != "#11" {
		t.Fatalf("got %+v, %v; want #11", res, err)
	}
	want := &Estimate{Median: 120_000, Low: 80_000, High: 200_000, Confidence: "good", Samples: 24,
		Sentence: "about 120k tokens (usually 80k to 200k, from 24 similar tasks)"}
	if !reflect.DeepEqual(res.Estimate, want) {
		t.Fatalf("estimate = %+v, want %+v", res.Estimate, want)
	}
	d := detail(res.Lease.ID)
	if d != "tier standard; estimate 120000 80000 200000 good 1" {
		t.Fatalf("claim_granted detail = %q", d)
	}
	if e, rest, ok := stats.CutEstimate(d); !ok || rest != "tier standard" || e.Median != 120_000 || e.Low != 80_000 || e.High != 200_000 || e.Group != 1 || e.Confidence != usage.ConfidenceGood {
		t.Fatalf("CutEstimate(%q) = %+v, %q, %v", d, e, rest, ok)
	}
	if b, rest := FixBranchIn(d); b != "" || rest != "" {
		t.Fatalf("FixBranchIn(%q) = %q, %q; want the estimate stripped", d, b, rest)
	}
	// Asking again renews the claim and shows the same estimate, even once
	// the stored ones change.
	r.Estimates = func(context.Context, string) ([]stats.EstimateRow, error) { return nil, nil }
	again, _ := r.Next(context.Background(), "acme/app", "builder-1")
	if again.Lease == nil || again.Lease.ID != res.Lease.ID || !reflect.DeepEqual(again.Estimate, want) {
		t.Fatalf("renewal: %+v, estimate %+v", again.Lease, again.Estimate)
	}
}

// With no history the answer carries the fixed default, as a guess; with
// no estimates kept, or none readable, it carries none and the task is
// still handed out. claim_task's answer is the same.
func TestEstimateGuessAndNone(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	r, detail := estimateRouter(t, nil, nil)
	res, _ := r.Claim(ctx, "acme/app", "builder-1", "fix-css", []string{"web/src/app.css"})
	want := &Estimate{Median: 200_000, Low: 200_000, High: 400_000, Confidence: "a guess",
		Sentence: "about 200k tokens (a guess: no history yet)"}
	if res.Status != Assigned || !reflect.DeepEqual(res.Estimate, want) {
		t.Fatalf("claim: %s, estimate %+v; want %+v", res.Status, res.Estimate, want)
	}
	if d := detail(res.Lease.ID); d != "estimate 200000 200000 400000 guess 6" {
		t.Fatalf("claim_granted detail = %q", d)
	}

	r, detail = estimateRouter(t, nil, errors.New("database down"))
	res, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil || res.Status != Assigned || res.Estimate != nil {
		t.Fatalf("estimates unreadable: %+v, %v; want assigned with no estimate", res, err)
	}
	if d := detail(res.Lease.ID); d != "tier standard; estimate none" {
		t.Fatalf("estimates unreadable: claim_granted detail %q, want the tier, closed with no estimate", d)
	}

	plain := newRouter(t, baseFake())
	if res, _ := plain.Next(ctx, "acme/app", "builder-1"); res.Status != Assigned || res.Estimate != nil {
		t.Fatalf("no estimates kept: %+v", res.Estimate)
	}
	if res, _ := plain.Claim(ctx, "acme/app", "builder-2", "x", []string{"web/src/app.css"}); res.Estimate != nil {
		t.Fatalf("no estimates kept, claim: %+v", res.Estimate)
	}
	// An answer that hands nothing out carries none.
	if res, _ := plain.Claim(ctx, "acme/app", "builder-3", "y", []string{"web/src/app.css"}); res.Status != Conflict || res.Estimate != nil {
		t.Fatalf("conflict: %s, %+v", res.Status, res.Estimate)
	}
}

// The ladder: the same tier, area and size, then area, then tier, then the
// tier's fixed default; an area of "" (paths at the top) is its own.
func TestPickEstimate(t *testing.T) {
	t.Parallel()
	est := func(m int64) usage.Estimate {
		return usage.Estimate{Median: m, Low: m, High: m, Samples: 5, Confidence: usage.ConfidenceFair}
	}
	rows := []stats.EstimateRow{
		{Role: "builder", Tier: "strong", Group: stats.EstimateBySize, Area: "internal", Size: "1", Estimate: est(1)},
		{Role: "builder", Tier: "strong", Group: stats.EstimateByArea, Area: "internal", Estimate: est(2)},
		{Role: "builder", Tier: "strong", Group: stats.EstimateByArea, Area: "", Estimate: est(4)},
		{Role: "builder", Tier: "strong", Group: stats.EstimateByTier, Estimate: est(3)},
		{Role: "reviewer", Tier: "light", Group: stats.EstimateByTier, Estimate: est(9)},
	}
	for _, c := range []struct {
		tier  string
		paths []string
		want  int64
		group int
	}{
		{"strong", []string{"internal/a.go"}, 1, 1},
		{"strong", []string{"internal/a.go", "internal/b.go"}, 2, 2},
		{"strong", []string{"README.md", "go.mod"}, 4, 2},
		{"strong", []string{"docs/a.md"}, 3, 3},
		{"light", []string{"docs/a.md"}, 60_000, 6}, // a reviewer's row isn't a builder's
	} {
		e := pickEstimate(rows, c.tier, c.paths, now)
		if e.Median != c.want || e.Group != c.group {
			t.Errorf("%s %v: got %d (group %d), want %d (group %d)", c.tier, c.paths, e.Median, e.Group, c.want, c.group)
		}
	}
}

// After the repository's own groups come its project's (group 4), then its
// organization's (group 5), then the fixed default.
func TestPickEstimateProjectAndOrganization(t *testing.T) {
	t.Parallel()
	est := func(m int64) usage.Estimate {
		return usage.Estimate{Median: m, Low: m, High: m, Samples: 5, Confidence: usage.ConfidenceFair}
	}
	rows := []stats.EstimateRow{
		{Role: "builder", Tier: "strong", Group: stats.EstimateByOrg, Estimate: est(5)},
		{Role: "builder", Tier: "strong", Group: stats.EstimateByProject, Estimate: est(4)},
		{Role: "builder", Tier: "strong", Group: stats.EstimateByArea, Area: "internal", Estimate: est(2)},
		{Role: "builder", Tier: "light", Group: stats.EstimateByOrg, Estimate: est(50)},
		{Role: "reviewer", Tier: "standard", Group: stats.EstimateByProject, Estimate: est(9)},
	}
	for _, c := range []struct {
		tier  string
		paths []string
		want  int64
		group int
	}{
		{"strong", []string{"internal/a.go"}, 2, stats.EstimateByArea}, // the repository's own first
		{"strong", []string{"docs/a.md"}, 4, stats.EstimateByProject},
		{"light", []string{"docs/a.md"}, 50, stats.EstimateByOrg},
		{"standard", []string{"docs/a.md"}, 200_000, 6}, // a reviewer's row isn't a builder's
	} {
		e := pickEstimate(rows, c.tier, c.paths, now)
		if e.Median != c.want || e.Group != c.group {
			t.Errorf("%s %v: got %d (group %d), want %d (group %d)", c.tier, c.paths, e.Median, e.Group, c.want, c.group)
		}
	}
}

// claim_granted keeps the estimate last, after "from …" and a fix-main
// claim's branch: the Events page (FixBranchIn's rest) and the stats (a
// takeover is "from …") read the Detail as before, and a session name
// can't pass for an estimate.
func TestEstimateDetailReadsAsBefore(t *testing.T) {
	t.Parallel()
	e := usage.Estimate{Median: 500_000, Low: 500_000, High: 1_000_000, Group: 6, Confidence: usage.ConfidenceGuess}
	r, _ := estimateRouter(t, nil, nil)
	l := lease.Lease{ID: "lease-1", Repo: "acme/app", Task: FixMainRef}
	b := FixMainBranch("claude/", "lease-1")
	if got, want := r.FixMainDetail(l, "from octo/b1"), "from octo/b1; branch "+b+"; estimate 200000 200000 400000 guess 6"; got != want {
		t.Fatalf("fix-main: %q, want %q", got, want)
	}
	for _, detail := range []string{"", "from octo/b1", "from octo/b1, octo/b2"} {
		d := stats.EstimateDetail(detail, e)
		if !strings.HasSuffix(d, "estimate 500000 500000 1000000 guess 6") {
			t.Fatalf("EstimateDetail(%q) = %q", detail, d)
		}
		if br, rest := FixBranchIn(d); br != "" || rest != detail {
			t.Errorf("FixBranchIn(%q) = %q, %q; want %q", d, br, rest, detail)
		}
		if got, rest, ok := stats.CutEstimate(d); !ok || got != e || rest != detail {
			t.Errorf("CutEstimate(%q) = %+v, %q, %v", d, got, rest, ok)
		}
		withBranch := stats.EstimateDetail(strings.TrimPrefix(detail+"; branch "+b, "; "), e)
		if br, rest := FixBranchIn(withBranch); br != b || rest != detail {
			t.Errorf("FixBranchIn(%q) = %q, %q", withBranch, br, rest)
		}
	}
	for _, bad := range []string{"from x; estimate 1 2 3 good 1", "estimate 3 2 1 good 1", "estimate 1 1 1 sure 1",
		"estimate 1 1 1 good 7", "estimate 1 1 1 good", "estimate -1 1 1 good 1", "estimate 01 1 1 good 1", "from estimate 1 1 1 good 1"} {
		if _, rest, ok := stats.CutEstimate(bad); ok || rest != bad {
			t.Errorf("CutEstimate(%q) read an estimate", bad)
		}
	}
	if d := stats.EstimateDetail("from x", usage.Estimate{}); d != "from x" {
		t.Errorf("no estimate: %q", d)
	}

	// A takeover's round reads the same with or without the estimate.
	evs := func(granted string) []stats.Event {
		at := now.Add(-time.Hour)
		return []stats.Event{
			{Event: events.Event{At: at, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "a", Task: "#5"}},
			{Event: events.Event{At: at.Add(time.Minute), Repo: "acme/app", Kind: events.ClaimReleased, Agent: "a", Task: "#5", Detail: "takeover"}},
			{Event: events.Event{At: at.Add(time.Minute), Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b", Task: "#5", Detail: granted}},
			{Event: events.Event{At: at.Add(2 * time.Minute), Repo: "acme/app", Kind: events.ClaimReleased, Agent: "b", Task: "#5"}},
		}
	}
	plain := stats.Tasks(evs("from a"), now)
	with := stats.Tasks(evs(stats.EstimateDetail("from a", e)), now)
	if !reflect.DeepEqual(plain, with) {
		t.Fatalf("task rounds differ with an estimate:\n%+v\n%+v", plain, with)
	}
}

// The stored estimates: one sample per merged task whose rounds all
// reported, grouped by tier, area and size; a task not seen whole, not
// merged, of no known tier, or with a round not known is left out, and a
// round whose area and size aren't known counts only for its tier.
func TestStatsEstimates(t *testing.T) {
	t.Parallel()
	u := func(f float64) *float64 { return &f }
	var rounds []stats.TaskSample
	add := func(task string, n int, s stats.TaskSample) {
		s.Task, s.Round, s.Taken = task, n, now.Add(-time.Duration(len(rounds)+1)*time.Hour)
		rounds = append(rounds, s)
	}
	for i := range 5 { // 5 tasks of 2 rounds each in internal, size 1
		task := "#" + string(rune('a'+i))
		add(task, 1, stats.TaskSample{Tier: "strong", Area: "internal", Size: "1", Usage: u(100)})
		add(task, 2, stats.TaskSample{Tier: "strong", Area: "internal", Size: "1", Usage: u(50), Merged: true})
	}
	for i := range 2 { // area not known: only the tier group
		add("#old"+string(rune('a'+i)), 1, stats.TaskSample{Tier: "strong", Usage: u(1000), Merged: true})
	}
	add("#open", 1, stats.TaskSample{Tier: "strong", Area: "internal", Size: "1", Usage: u(9)})                  // not merged
	add("#unknown", 1, stats.TaskSample{Tier: "strong", Area: "internal", Size: "1", Merged: true})              // usage not known
	add("#partial", 2, stats.TaskSample{Tier: "strong", Area: "internal", Size: "1", Usage: u(9), Merged: true}) // round 1 not seen
	add("#notier", 1, stats.TaskSample{Area: "internal", Size: "1", Usage: u(9), Merged: true})
	add("#light", 1, stats.TaskSample{Tier: "light", Area: "docs", Size: "1", Usage: u(9), Merged: true})
	got := stats.Estimates("acme/app", rounds, now)
	type key struct {
		tier, area, size string
		group, samples   int
		median           int64
	}
	var keys []key
	for _, g := range got {
		if g.Role != "builder" {
			t.Errorf("role %q", g.Role)
		}
		keys = append(keys, key{g.Tier, g.Area, g.Size, g.Group, g.Estimate.Samples, g.Estimate.Median})
	}
	want := []key{
		{"strong", "", "", stats.EstimateByTier, 7, 150},
		{"strong", "internal", "", stats.EstimateByArea, 5, 150},
		{"strong", "internal", "1", stats.EstimateBySize, 5, 150},
	}
	if !reflect.DeepEqual(keys, want) {
		t.Fatalf("got %+v\nwant %+v", keys, want)
	}
	if stats.Estimates("acme/app", nil, now) != nil {
		t.Fatal("no rounds: want no rows")
	}
}

// estimateStore is a stats.WorkerStore and stats.EstimateStore in memory.
type estimateStore struct {
	evs     []stats.Event
	samples []stats.TaskSample
	mu      sync.Mutex
	shown   []stats.TaskShown
	saved   []stats.EstimateRow
	since   time.Time
	saves   int
}

func (s *estimateStore) EventRepos(context.Context, time.Time) ([]string, error) {
	return []string{"acme/app"}, nil
}
func (s *estimateStore) Events(context.Context, string, time.Time, []int, []string) ([]stats.Event, error) {
	return s.evs, nil
}
func (s *estimateStore) Save(context.Context, stats.Rows) error { return nil }
func (s *estimateStore) TryLock(context.Context, string) (func(), bool) {
	return func() {}, true
}
func (s *estimateStore) DeleteOld(context.Context, time.Time) error { return nil }
func (s *estimateStore) UsageInputs(context.Context, string, time.Time) (stats.UsageInputs, error) {
	return stats.UsageInputs{}, nil
}
func (s *estimateStore) SaveUsage(context.Context, stats.UsageRows) error {
	return errors.New("SaveUsage called: the estimates store's SaveUsageShown should be")
}
func (s *estimateStore) SaveUsageShown(_ context.Context, _ stats.UsageRows, shown []stats.TaskShown) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.shown = shown
	return nil
}
func (s *estimateStore) TaskSamples(_ context.Context, _ string, since time.Time) ([]stats.TaskSample, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.since = since
	return s.samples, nil
}
func (s *estimateStore) SaveEstimates(_ context.Context, _ string, list []stats.EstimateRow, _ time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saved, s.saves = list, s.saves+1
	return nil
}

// A refresh writes each round's shown estimate, area and size, and
// rewrites the repository's estimates from the last 90 days.
func TestWorkerRefreshWritesEstimates(t *testing.T) {
	t.Parallel()
	u := func(f float64) *float64 { return &f }
	shown := usage.Estimate{Median: 200_000, Low: 200_000, High: 400_000, Group: 6, Confidence: usage.ConfidenceGuess}
	taken := now.Add(-time.Hour)
	s := &estimateStore{evs: []stats.Event{
		{Event: events.Event{At: taken, Repo: "acme/app", Kind: events.ClaimGranted, Agent: "b", Task: "#5",
			Detail: stats.EstimateDetail("", shown), Paths: events.ClaimPaths([]string{"internal/a.go", "internal/b.go"})}},
	}}
	for i := range 5 {
		s.samples = append(s.samples, stats.TaskSample{Task: "#" + string(rune('a'+i)), Round: 1, Taken: now.Add(-24 * time.Hour),
			Tier: "standard", Area: "internal", Size: "2-3", Usage: u(float64(100 * (i + 1))), Merged: true})
	}
	w := &stats.Worker{Store: s, Usage: s, Now: func() time.Time { return now }}
	if err := w.Refresh(context.Background(), "acme/app", now); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.saves != 1 || len(s.saved) != 3 {
		t.Fatalf("estimates saved %d times: %+v", s.saves, s.saved)
	}
	if got := s.saved[2]; got.Group != stats.EstimateBySize || got.Estimate.Median != 300 || got.Estimate.Samples != 5 {
		t.Fatalf("by size: %+v", got)
	}
	if !s.since.Equal(now.Add(-stats.EstimateWindow)) {
		t.Fatalf("samples read since %v, want 90 days back", s.since)
	}
	want := []stats.TaskShown{{Task: "#5", Round: 1, Area: "internal", Size: "2-3", Estimate: &shown}}
	if !reflect.DeepEqual(s.shown, want) {
		t.Fatalf("shown = %+v, want %+v", s.shown, want)
	}
}

// A claim of a task in the cached list keeps the task's own tier, before
// the estimate; a claim of a task not in it keeps none, as before, and
// FixBranchIn reads both.
func TestClaimDetailKeepsTheTaskTier(t *testing.T) {
	t.Parallel()
	r, detail := estimateRouter(t, nil, nil)
	res, err := r.Next(context.Background(), "acme/app", "builder-1")
	if err != nil || res.Status != Assigned || res.Task.Ref != "#11" {
		t.Fatalf("got %+v, %v; want #11", res, err)
	}
	d := detail(res.Lease.ID)
	want := "tier " + cmp.Or(res.Task.Tier, TierStandard) + "; estimate 200000 200000 400000 guess 6"
	if d != want {
		t.Fatalf("detail = %q, want %q", d, want)
	}
	if br, rest := FixBranchIn(d); br != "" || rest != "" {
		t.Errorf("FixBranchIn(%q) = %q, %q; want the Detail without tier and estimate", d, br, rest)
	}
	for _, old := range []string{"from a; tier strong; estimate 1 1 1 good 1", "from a; tier strong"} {
		if _, rest := FixBranchIn(old); rest != "from a" {
			t.Errorf("FixBranchIn(%q) rest = %q", old, rest)
		}
	}
	l := lease.Lease{ID: "x", Repo: "acme/app", Task: "#999"}
	if got := r.FixMainDetail(l, "from a"); strings.Contains(got, "tier") {
		t.Errorf("task not in the list: %q", got)
	}
}

// After a restart (a fresh Router on the same store) a renewal shows the
// estimate claim_granted recorded, not a new one worked out from estimates
// that changed meanwhile.
func TestEstimateSurvivesARestart(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	good := usage.Estimate{Median: 120_000, Low: 80_000, High: 200_000, Samples: 24, Group: 1, Confidence: usage.ConfidenceGood}
	rows := []stats.EstimateRow{{Role: "builder", Tier: "standard", Group: stats.EstimateBySize, Area: "web", Size: "2-3", Estimate: good}}
	r, _ := estimateRouter(t, rows, nil)
	r.Events = &events.Log{}
	r.Leases.OnEvent = func(kind string, l lease.Lease) {
		if kind == "granted" {
			r.Events.Add(events.Event{At: r.now(), Repo: l.Repo, Kind: events.ClaimGranted, Agent: l.Agent, Task: l.Task, Detail: r.FixMainDetail(l, "")})
		}
	}
	first, err := r.Next(ctx, "acme/app", "builder-1")
	if err != nil || first.Status != Assigned || first.Estimate == nil || first.Estimate.Median != 120_000 {
		t.Fatalf("first answer: %+v, %v", first, err)
	}
	restarted := &Router{Src: r.Src, Leases: r.Leases, Config: r.Config, Now: r.Now, Events: r.Events,
		Estimates: func(context.Context, string) ([]stats.EstimateRow, error) { return nil, nil }}
	again, err := restarted.Next(ctx, "acme/app", "builder-1")
	if err != nil || again.Lease == nil || again.Lease.ID != first.Lease.ID {
		t.Fatalf("renewal: %+v, %v", again, err)
	}
	// claim_granted doesn't keep the sample count, so the sentence leaves it out.
	want := &Estimate{Median: 120_000, Low: 80_000, High: 200_000, Confidence: "good", Sentence: "about 120k tokens (usually 80k to 200k)"}
	if !reflect.DeepEqual(again.Estimate, want) {
		t.Fatalf("after a restart the estimate is %+v, want %+v", again.Estimate, want)
	}
}

package route

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/stats"
)

// upToDateFake is a git host that tells the up-to-date rule.
type upToDateFake struct {
	*fake
	required, known bool
	err             error
	reads           int
	branch          string
}

func (f *upToDateFake) RequiresUpToDate(_ context.Context, _, _, branch string) (bool, bool, error) {
	f.reads++
	f.branch = branch
	return f.required, f.known, f.err
}

// thirtyMerges are 30 merged pull requests: 5 min of tests a run, 2 hours
// from claim to ready. At 12 merges an hour that is room for 25 agents.
func thirtyMerges() []stats.Pull {
	var rows []stats.Pull
	for i := 0; i < 30; i++ {
		rows = append(rows, stats.Pull{Outcome: stats.OutcomeMerged, Ended: now.Add(-time.Duration(i+1) * time.Hour),
			Seconds: map[string]float64{stats.PartTests: 300, stats.PartWorking: 7200}, Started: map[string]int{stats.PartTests: 1}})
	}
	return rows
}

func ceilingRouter(t *testing.T, uf *upToDateFake, rows []stats.Pull) (*Router, *int) {
	t.Helper()
	r := newRouter(t, uf.fake)
	r.Src = uf
	reads := 0
	r.MergedPulls = func(_ context.Context, repo string, from, to time.Time) ([]stats.Pull, error) {
		reads++
		if to.Sub(from) != 7*24*time.Hour {
			t.Errorf("asked for %v to %v, want the last 7 days", from, to)
		}
		return rows, nil
	}
	return r, &reads
}

func TestStatusMergeCeilingCapsTarget(t *testing.T) {
	ctx := context.Background()
	uf := &upToDateFake{fake: baseFake(), required: true, known: true}
	r, _ := ceilingRouter(t, uf, thirtyMerges())
	r.Config.Pace.MaxAgents = 100
	r.Config.Pace.MinAgents = 1
	r.Src = uf

	// Agents already working at the ceiling: the target stays under it.
	for i := 0; i < 30; i++ {
		if _, err := r.Leases.Grant("acme/app", fmt.Sprintf("builder-%d", i), fmt.Sprintf("#%d", 100+i), []string{fmt.Sprintf("dir%d/**", i)}, time.Hour, now); err != nil {
			t.Fatal(err)
		}
	}
	st, err := r.Status(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	if st.Target != 25 || st.MergesPerHour != 12 {
		t.Fatalf("target %d, merges an hour %d (%s), want 25 and 12", st.Target, st.MergesPerHour, st.PaceReason)
	}
	if uf.branch != "main" {
		t.Errorf("asked the rule of branch %q, want the default branch", uf.branch)
	}
}

func TestMergeCeilingUnknownKeepsTodaysPace(t *testing.T) {
	ctx := context.Background()
	for name, uf := range map[string]*upToDateFake{
		"rule off":           {fake: baseFake(), required: false, known: true},
		"rule can't be read": {fake: baseFake(), err: errors.New("no access")},
		"rule not known":     {fake: baseFake(), required: true, known: false},
	} {
		r, _ := ceilingRouter(t, uf, thirtyMerges())
		if c := r.mergeCeiling(ctx, "acme/app", "main", now); c != nil {
			t.Errorf("%s: ceiling %+v, want none", name, c)
		}
	}
	// Under 20 merges in 7 days: unknown.
	uf := &upToDateFake{fake: baseFake(), required: true, known: true}
	r, _ := ceilingRouter(t, uf, thirtyMerges()[:19])
	if c := r.mergeCeiling(ctx, "acme/app", "main", now); c != nil {
		t.Errorf("19 merges: ceiling %+v, want none", c)
	}
	// A Source that can't read the rule, or no stats rows: none either.
	r = newRouter(t, baseFake())
	r.MergedPulls = func(context.Context, string, time.Time, time.Time) ([]stats.Pull, error) { return thirtyMerges(), nil }
	if c := r.mergeCeiling(ctx, "acme/app", "main", now); c != nil {
		t.Errorf("no reader: ceiling %+v, want none", c)
	}
	st, err := r.Status(ctx, "acme/app")
	if err != nil || st.MergesPerHour != 0 {
		t.Errorf("status %+v, %v: want no limit", st, err)
	}
}

// The ceiling is read again only every ceilingEvery, and a failing read
// keeps the last one until it is ceilingStale old.
func TestMergeCeilingReadSpreadOverTime(t *testing.T) {
	ctx := context.Background()
	uf := &upToDateFake{fake: baseFake(), required: true, known: true}
	r, rows := ceilingRouter(t, uf, thirtyMerges())
	clock := now
	r.Now = func() time.Time { return clock }
	if c := r.mergeCeiling(ctx, "acme/app", "main", clock); c == nil || c.Agents() != 25 {
		t.Fatalf("ceiling %+v, want 25 agents", c)
	}
	if c := r.mergeCeiling(ctx, "acme/app", "main", clock.Add(ceilingEvery-time.Second)); c == nil || uf.reads != 1 || *rows != 1 {
		t.Fatalf("read again too soon: %d rule reads, %d row reads", uf.reads, *rows)
	}
	uf.err = errors.New("down")
	if c := r.mergeCeiling(ctx, "acme/app", "main", clock.Add(ceilingEvery)); c == nil || uf.reads != 2 {
		t.Fatalf("a failed read dropped the last ceiling too soon (%d rule reads)", uf.reads)
	}
	// The failed read isn't repeated within ceilingEvery either.
	if c := r.mergeCeiling(ctx, "acme/app", "main", clock.Add(ceilingEvery+time.Minute)); c == nil || uf.reads != 2 {
		t.Fatalf("a refused read was repeated too soon: %d rule reads", uf.reads)
	}
	if c := r.mergeCeiling(ctx, "acme/app", "main", clock.Add(ceilingStale+time.Minute)); c != nil {
		t.Fatalf("ceiling %+v after a stale read, want none", c)
	}
}

// A rule the code host always refuses (no permission) is asked about once
// every ceilingEvery, not with every snapshot.
func TestMergeCeilingRefusedReadNotRepeated(t *testing.T) {
	ctx := context.Background()
	uf := &upToDateFake{fake: baseFake(), err: errors.New("no access")}
	r, _ := ceilingRouter(t, uf, thirtyMerges())
	for i := 0; i < 9; i++ {
		if c := r.mergeCeiling(ctx, "acme/app", "main", now.Add(time.Duration(i)*time.Minute)); c != nil {
			t.Fatalf("ceiling %+v, want none", c)
		}
	}
	if uf.reads != 1 {
		t.Fatalf("%d reads in 9 minutes, want 1", uf.reads)
	}
	r.mergeCeiling(ctx, "acme/app", "main", now.Add(ceilingEvery))
	if uf.reads != 2 {
		t.Fatalf("%d reads after ceilingEvery, want 2", uf.reads)
	}
}

// With trains on, the ceiling is train size × 60 ÷ the train's CI minutes
// (30 an hour for 6 pull requests and 12 minutes, not the 12 an hour of the
// pull requests' own 5 minute runs), and the host's rule isn't read; with
// no train minutes yet it falls back to today's (#5872).
func TestMergeCeilingFollowsTrain(t *testing.T) {
	ctx := context.Background()
	uf := &upToDateFake{fake: baseFake(), required: true, known: true}
	r, _ := ceilingRouter(t, uf, thirtyMerges())
	size, mins := 6, 12.0
	r.Trains = func(context.Context, string) (int, float64) { return size, mins }
	c := r.mergeCeiling(ctx, "acme/app", "main", now)
	if c == nil || c.PerHour != 30 {
		t.Fatalf("ceiling %+v, want 30 an hour", c)
	}
	if uf.reads != 0 {
		t.Errorf("read the up-to-date rule %d times with trains on, want none", uf.reads)
	}
	// No landed train yet: the pull requests' own CI counts, as before.
	uf2 := &upToDateFake{fake: baseFake(), required: true, known: true}
	r2, _ := ceilingRouter(t, uf2, thirtyMerges())
	r2.Trains = func(context.Context, string) (int, float64) { return 6, 0 }
	if c := r2.mergeCeiling(ctx, "acme/app", "main", now); c == nil || c.PerHour != 12 {
		t.Errorf("no train minutes: ceiling %+v, want 12 an hour", c)
	}
}

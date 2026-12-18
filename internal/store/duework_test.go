package store

import (
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// #4898: due_work rows are added and dropped with a job's repositories,
// listed due longest first, leased to one holder at a time, saved only by
// their holder, and woken by events except while backing off.
func TestDueWork(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

	added, dropped, err := db.SyncDueWork(ctx, "sweep", []string{"Acme/App", "acme/app", "acme/web", "acme/old"}, now)
	if err != nil || added != 3 || dropped != 0 {
		t.Fatalf("first sync: added %d dropped %d err %v", added, dropped, err)
	}
	if _, _, err := db.SyncDueWork(ctx, "server", []string{""}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	// acme/old is gone; existing rows keep their times.
	added, dropped, err = db.SyncDueWork(ctx, "sweep", []string{"acme/app", "acme/web"}, now.Add(time.Hour))
	if err != nil || added != 0 || dropped != 1 {
		t.Fatalf("second sync: added %d dropped %d err %v", added, dropped, err)
	}
	if _, ok, _ := db.DuePairOf(ctx, "sweep", "acme/old"); ok {
		t.Fatal("a gone repository's row was kept")
	}

	// Due longest first; jobs not asked for are left out; n caps the list.
	got, err := db.DueWork(ctx, []string{"sweep", "server"}, now, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Job != "server" || got[0].Repo != "" || got[1].Repo != "acme/app" || got[2].Repo != "acme/web" {
		t.Fatalf("due: %+v", got)
	}
	if got, _ := db.DueWork(ctx, []string{"sweep"}, now, 1); len(got) != 1 || got[0].Repo != "acme/app" {
		t.Fatalf("capped: %+v", got)
	}
	if got, _ := db.DueWork(ctx, []string{"sweep"}, now.Add(-time.Second), 10); len(got) != 0 {
		t.Fatalf("not due yet, but listed: %+v", got)
	}

	// One holder at a time, until the lease ends.
	until := now.Add(5 * time.Minute)
	if ok, _, err := db.TakeDueWork(ctx, "sweep", "Acme/App", "copy-a", now, until); !ok || err != nil {
		t.Fatalf("take: %v %v", ok, err)
	}
	if ok, _, _ := db.TakeDueWork(ctx, "sweep", "acme/app", "copy-b", now, until); ok {
		t.Fatal("leased to two copies")
	}
	if got, _ := db.DueWork(ctx, []string{"sweep"}, now, 10); len(got) != 1 || got[0].Repo != "acme/web" {
		t.Fatalf("a leased pair is listed as due: %+v", got)
	}
	if ok, _, _ := db.TakeDueWork(ctx, "sweep", "acme/missing", "copy-a", now, until); ok {
		t.Fatal("took a pair with no row")
	}
	if _, _, err := db.TakeDueWork(ctx, "sweep", "acme/web", "", now, until); err == nil {
		t.Fatal("took a lease without a holder")
	}
	if _, _, err := db.TakeDueWork(ctx, "sweep", "acme/web", "copy-a", now, now); err == nil {
		t.Fatal("took a lease that ends when it starts")
	}

	// Only the holder saves its run.
	next := now.Add(10 * time.Minute)
	if ok, _ := db.DoneDueWork(ctx, "sweep", "acme/app", "copy-b", now, next, 0); ok {
		t.Fatal("saved by a copy that doesn't hold the lease")
	}
	if ok, err := db.DoneDueWork(ctx, "sweep", "acme/app", "copy-a", now.Add(time.Second), next, 0); !ok || err != nil {
		t.Fatalf("done: %v %v", ok, err)
	}
	p, ok, err := db.DuePairOf(ctx, "sweep", "acme/app")
	if !ok || err != nil || !p.Next.Equal(next) || !p.LastRun.Equal(now.Add(time.Second)) || p.Holder != "" || !p.HeldUntil.IsZero() {
		t.Fatalf("saved run: %+v %v %v", p, ok, err)
	}

	// A lease that ended can be taken by another copy; the first copy's
	// late save is refused.
	if ok, _, _ := db.TakeDueWork(ctx, "sweep", "acme/web", "copy-a", now, until); !ok {
		t.Fatal("take acme/web")
	}
	if ok, _, _ := db.TakeDueWork(ctx, "sweep", "acme/web", "copy-b", until, until.Add(time.Minute)); !ok {
		t.Fatal("an ended lease wasn't taken over")
	}
	if ok, _ := db.DoneDueWork(ctx, "sweep", "acme/web", "copy-a", until, next, 0); ok {
		t.Fatal("a lease that was taken over was saved by its old holder")
	}

	// Not due until woken: zero next; an event wakes it.
	if ok, _ := db.DoneDueWork(ctx, "sweep", "acme/web", "copy-b", until, time.Time{}, 0); !ok {
		t.Fatal("done with no next")
	}
	if p, _, _ := db.DuePairOf(ctx, "sweep", "acme/web"); !p.Next.IsZero() {
		t.Fatalf("stopped pair has a due time: %+v", p)
	}
	if got, _ := db.DueWork(ctx, []string{"sweep"}, now.Add(1000*time.Hour), 10); len(got) != 1 || got[0].Repo != "acme/app" {
		t.Fatalf("a stopped pair is listed: %+v", got)
	}
	wake := now.Add(2 * time.Hour)
	if err := db.WakeDueWork(ctx, "sweep", "Acme/Web", wake); err != nil {
		t.Fatal(err)
	}
	if p, _, _ := db.DuePairOf(ctx, "sweep", "acme/web"); !p.Next.Equal(wake) {
		t.Fatalf("woken: %+v", p)
	}
	// A later wake doesn't put it off; an earlier one brings it forward.
	_ = db.WakeDueWork(ctx, "sweep", "acme/web", wake.Add(time.Hour))
	_ = db.WakeDueWork(ctx, "sweep", "acme/web", wake.Add(-time.Hour))
	if p, _, _ := db.DuePairOf(ctx, "sweep", "acme/web"); !p.Next.Equal(wake.Add(-time.Hour)) {
		t.Fatalf("woken twice: %+v", p)
	}
	// A wake of a pair with no row makes none: the job doesn't run for
	// that repository, and its next sync would drop the row anyway.
	if err := db.WakeDueWork(ctx, "sweep", "acme/new", wake); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := db.DuePairOf(ctx, "sweep", "acme/new"); ok {
		t.Fatal("waking an unknown repository made a row")
	}

	// A pair backing off keeps its back-off when woken.
	if ok, _, _ := db.TakeDueWork(ctx, "sweep", "acme/app", "copy-a", next, next.Add(time.Minute)); !ok {
		t.Fatal("take to fail")
	}
	retry := next.Add(time.Hour)
	if ok, _ := db.DoneDueWork(ctx, "sweep", "acme/app", "copy-a", next, retry, 2); !ok {
		t.Fatal("done failed run")
	}
	_ = db.WakeDueWork(ctx, "sweep", "acme/app", next)
	if p, _, _ := db.DuePairOf(ctx, "sweep", "acme/app"); !p.Next.Equal(retry) || p.Failures != 2 {
		t.Fatalf("a wake cut a back-off short: %+v", p)
	}

	// A wake while a pair runs is kept for after the run: its own time
	// when that is sooner, the wake when the run has none or a later one;
	// a run that fails backs off anyway.
	for _, c := range []struct {
		name     string
		own      time.Time
		failures int
		want     time.Time
	}{
		{"no own time", time.Time{}, 0, now},
		{"later own time", now.Add(time.Hour), 0, now},
		{"sooner own time", now.Add(-time.Minute), 0, now.Add(-time.Minute)},
		{"failed", now.Add(time.Hour), 1, now.Add(time.Hour)},
	} {
		repo := "acme/woken-" + strings.ReplaceAll(c.name, " ", "-")
		if _, _, err := db.SyncDueWork(ctx, "woken", []string{repo}, now); err != nil {
			t.Fatal(err)
		}
		if ok, _, _ := db.TakeDueWork(ctx, "woken", repo, "copy-a", now, until); !ok {
			t.Fatalf("%s: take", c.name)
		}
		if err := db.WakeDueWork(ctx, "woken", repo, now); err != nil {
			t.Fatal(err)
		}
		if ok, _ := db.DoneDueWork(ctx, "woken", repo, "copy-a", now, c.own, c.failures); !ok {
			t.Fatalf("%s: done", c.name)
		}
		if p, _, _ := db.DuePairOf(ctx, "woken", repo); !p.Next.Equal(c.want) {
			t.Fatalf("%s: next %v, want %v", c.name, p.Next, c.want)
		}
	}
	// Without a wake, a run's own time is saved as it is, even after the
	// lease moved next_due to its end.
	if _, _, err := db.SyncDueWork(ctx, "unwoken", []string{"acme/app"}, now); err != nil {
		t.Fatal(err)
	}
	if ok, _, _ := db.TakeDueWork(ctx, "unwoken", "acme/app", "copy-a", now, until); !ok {
		t.Fatal("take unwoken")
	}
	if p, _, _ := db.DuePairOf(ctx, "unwoken", "acme/app"); !p.Next.Equal(until) {
		t.Fatalf("a leased pair isn't due at its lease's end: %+v", p)
	}
	if ok, _ := db.DoneDueWork(ctx, "unwoken", "acme/app", "copy-a", now, until.Add(time.Hour), 0); !ok {
		t.Fatal("done unwoken")
	}
	if p, _, _ := db.DuePairOf(ctx, "unwoken", "acme/app"); !p.Next.Equal(until.Add(time.Hour)) {
		t.Fatalf("unwoken: %+v", p)
	}

	if _, _, err := db.SyncDueWork(ctx, "", nil, now); err == nil {
		t.Fatal("synced a job without a name")
	}
	if err := db.WakeDueWork(ctx, "", "acme/app", now); err == nil {
		t.Fatal("woke a job without a name")
	}
}

// #4898: of many copies asking for one due pair at once, one gets it.
func TestTakeDueWorkOnce(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	if _, _, err := db.SyncDueWork(ctx, "sweep", []string{"acme/app"}, now); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var took atomic.Int32
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, _, err := db.TakeDueWork(ctx, "sweep", "acme/app", string(rune('a'+i)), now, now.Add(time.Minute))
			if err != nil {
				t.Error(err)
			}
			if ok {
				took.Add(1)
			}
		}()
	}
	wg.Wait()
	if took.Load() != 1 {
		t.Fatalf("%d copies took the lease", took.Load())
	}
}

// #5033: rows of per-copy jobs whose copy stopped (nothing run, leased or
// due for the idle time) are dropped, a bounded batch at a time; a live
// copy's rows, other jobs' rows and the caller's own are kept.
func TestDropStaleDueWork(t *testing.T) {
	t.Parallel()

	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	old := now.Add(-3 * time.Hour)
	prefixes := []string{"copy-reads:", "leader-look:"}

	for _, job := range []string{"copy-reads:dead", "leader-look:dead", "copy-reads:live", "copy-reads:me", "sweep"} {
		if _, _, err := db.SyncDueWork(ctx, job, []string{""}, old); err != nil {
			t.Fatal(err)
		}
		// Run it long ago; the live copy ran just now.
		ran := old
		if job == "copy-reads:live" {
			ran = now.Add(-time.Minute)
		}
		if ok, _, err := db.TakeDueWork(ctx, job, "", "h", old, old.Add(time.Minute)); err != nil || !ok {
			t.Fatalf("take %s: %v %v", job, ok, err)
		}
		if _, err := db.DoneDueWork(ctx, job, "", "h", ran, ran.Add(time.Second), 0); err != nil {
			t.Fatal(err)
		}
	}
	// A copy that never ran but registered just now isn't stopped.
	if _, _, err := db.SyncDueWork(ctx, "copy-reads:new", []string{""}, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}

	// The batch is bounded.
	if n, err := db.DropStaleDueWork(ctx, prefixes, []string{"copy-reads:me"}, now.Add(-time.Hour), 1); err != nil || n != 1 {
		t.Fatalf("batch of one dropped %d, %v", n, err)
	}
	// Several copies at once drop each row once.
	var wg sync.WaitGroup
	var total atomic.Int64
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			n, err := db.DropStaleDueWork(ctx, prefixes, []string{"copy-reads:me"}, now.Add(-time.Hour), 10)
			if err != nil {
				t.Error(err)
			}
			total.Add(n)
		}()
	}
	wg.Wait()
	if total.Load() != 1 {
		t.Fatalf("the rest dropped %d rows, want 1 (two stopped rows in all)", total.Load())
	}
	for job, want := range map[string]bool{
		"copy-reads:dead": false, "leader-look:dead": false,
		"copy-reads:live": true, "copy-reads:me": true, "copy-reads:new": true, "sweep": true,
	} {
		if _, ok, _ := db.DuePairOf(ctx, job, ""); ok != want {
			t.Errorf("%s kept = %v, want %v", job, ok, want)
		}
	}
}

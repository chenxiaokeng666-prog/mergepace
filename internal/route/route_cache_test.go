package route

import (
	"context"
	"testing"
	"time"
)

func TestSnapshotIsCached(t *testing.T) {
	f := baseFake()
	r := newRouter(t, f)
	r.Next(context.Background(), "acme/app", "a")
	r.Next(context.Background(), "acme/app", "b")
	if f.reads != 1 {
		t.Fatalf("read the repo %d times, want 1 (cached)", f.reads)
	}
}

// A webhook that lands while GitHub is being read must not be lost.
func TestInvalidateDuringReadIsKept(t *testing.T) {
	f := baseFake()
	r := newRouter(t, f)
	f.during = func() { r.Invalidate("Acme/App") }
	ctx := context.Background()
	r.Next(ctx, "acme/app", "a1")
	r.Next(ctx, "acme/app", "a2")
	if f.pulls != 2 {
		t.Fatalf("read open PRs %d times, want 2 (the first read was stale)", f.pulls)
	}
	r.Next(ctx, "acme/app", "a3")
	if f.pulls != 2 {
		t.Fatalf("read open PRs %d times, want the second read cached", f.pulls)
	}
}

func TestNameSpellingSharesOneCache(t *testing.T) {
	f := baseFake()
	r := newRouter(t, f)
	ctx := context.Background()
	for _, name := range []string{"acme/app", "ACME/app", "Acme/App"} {
		if _, err := r.Status(ctx, name); err != nil {
			t.Fatal(err)
		}
	}
	if f.pulls != 1 {
		t.Fatalf("read open PRs %d times for 3 spellings, want 1", f.pulls)
	}
	r.Leases.Grant("acme/app", "a1", "#1", nil, time.Hour, now)
	if st, _ := r.Status(ctx, "ACME/APP"); st.Agents != 1 {
		t.Fatalf("ACME/APP shows %d agents, want 1", st.Agents)
	}
}

// An invalidation while the list is being read means the list may be
// stale: it isn't treated as checked.
func TestReadInvalidatedIsNotFresh(t *testing.T) {
	f := baseFake()
	r := newRouter(t, f)
	slow := &blockingIssues{fake: f, entered: make(chan struct{}, 1), release: make(chan struct{})}
	r.Src = slow
	got := make(chan bool, 1)
	go func() {
		_, read, _ := r.readTasks(context.Background(), "acme/app", true)
		got <- read
	}()
	<-slow.entered
	r.Invalidate("acme/app")
	close(slow.release)
	if <-got {
		t.Fatal("a list invalidated during its read was reported fresh")
	}
}

// The file list is read once per head commit; the head itself at most once
// a minute unless a webhook says the repository changed.
func TestFileListCachedPerHead(t *testing.T) {
	f := baseFake()
	r, l := listedRouter(t, f, "web/src/settings/page.tsx")
	clock := now
	r.Now = func() time.Time { return clock }
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := r.Queue(ctx, "acme/app"); err != nil {
			t.Fatal(err)
		}
	}
	if l.heads != 1 || l.trees != 1 {
		t.Fatalf("%d head and %d list reads, want 1 and 1", l.heads, l.trees)
	}
	clock = clock.Add(2 * time.Minute) // head read again, same commit
	r.Queue(ctx, "acme/app")
	if l.heads != 2 || l.trees != 1 {
		t.Fatalf("%d head and %d list reads, want 2 and 1", l.heads, l.trees)
	}
	l.head = "c2"
	r.Invalidate("acme/app") // a push
	r.Queue(ctx, "acme/app")
	if l.heads != 3 || l.trees != 2 || l.treeAtSHA != "c2" {
		t.Fatalf("%d head and %d list reads at %s, want 3 and 2 at c2", l.heads, l.trees, l.treeAtSHA)
	}
	// A list cut short is kept for its head too: not read again.
	l.head, l.cut = "c3", true
	r.Invalidate("acme/app")
	r.Queue(ctx, "acme/app")
	r.Invalidate("acme/app")
	r.Queue(ctx, "acme/app")
	if l.trees != 3 {
		t.Fatalf("%d list reads, want 3", l.trees)
	}
}

// Reads of the same generation can finish out of order: the one that
// started first and finished last never replaces the newer cached one (#729).
func TestSlowReadKeepsNewerCachedSnapshot(t *testing.T) {
	ctx := context.Background()
	r := newRouter(t, baseFake())
	clock := now.Add(time.Minute)
	r.Now = func() time.Time { return clock }
	fresh, err := r.readSnapshot(ctx, "acme/app") // started later, finished first
	if err != nil {
		t.Fatal(err)
	}
	clock = now
	if _, err := r.readSnapshot(ctx, "acme/app"); err != nil { // started first, finished last
		t.Fatal(err)
	}
	r.mu.Lock()
	got := r.cachedLocked("acme/app")
	r.mu.Unlock()
	if got != fresh {
		t.Fatalf("cached snapshot read at %v, want the newer one read at %v", got.at, fresh.at)
	}
}

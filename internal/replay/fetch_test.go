package replay

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/codehost/codehosttest"
	"github.com/mergepace/mergepace/internal/config"
)

// fakeHost is a made-up code host (codehosttest.Fake) with a history of
// pull requests that can change, counting the reads replay makes.
type fakeHost struct {
	*codehosttest.Fake
	mu       sync.Mutex
	calls    map[string]int // by kind: repo, pulls, files, runs
	failList bool           // the next list reads fail
}

const fakeRepoID = "r1"

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()
	f := &fakeHost{Fake: codehosttest.NewFake(), calls: map[string]int{}}
	f.AddRepo(fakeRepoID, "o/r")
	return f
}

func (f *fakeHost) note(kind string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls[kind]++
}

func (f *fakeHost) Repo(ctx context.Context, path string) (codehost.Repo, error) {
	f.note("repo")
	return f.Fake.Repo(ctx, path)
}

func (f *fakeHost) ChangesBetween(ctx context.Context, id string, from, to time.Time) ([]codehost.Change, error) {
	f.note("pulls")
	f.mu.Lock()
	fail := f.failList
	f.mu.Unlock()
	if fail {
		return nil, errors.New("the host is down")
	}
	return f.Fake.ChangesBetween(ctx, id, from, to)
}

func (f *fakeHost) ChangeFiles(ctx context.Context, id string, n int) (codehost.Files, error) {
	f.note("files")
	return f.Fake.ChangeFiles(ctx, id, n)
}

func (f *fakeHost) RunsBetween(ctx context.Context, id, branch string, from, to time.Time) ([]codehost.Run, error) {
	f.note("runs")
	return f.Fake.RunsBetween(ctx, id, branch, from, to)
}

// add makes pull request n as of updated: closed (merged) at closed, or
// open when closed is zero.
func (f *fakeHost) add(n int, created, updated, closed time.Time, branch string, files ...string) {
	c := codehost.Change{Number: n, Title: "change", Head: branch, Created: created, Updated: updated, Closed: closed, State: codehost.ChangeOpen}
	if !closed.IsZero() {
		c.Merged, c.State = closed, codehost.ChangeMerged
	}
	f.Put(fakeRepoID, c, codehost.Files{Paths: files})
}

func (f *fakeHost) count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[kind]
}

func (f *fakeHost) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = map[string]int{}
}

func fullRead(t *testing.T, f *fakeHost, from, to time.Time) Data {
	t.Helper()
	d, err := Fetch(t.Context(), f, "o", "r", from, to, nil)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func cachedRead(t *testing.T, c *Cache, f *fakeHost, from, to time.Time) Data {
	t.Helper()
	d, err := c.Basics(t.Context(), f, "o", "r", from, to, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Files(t.Context(), f, &d, nil); err != nil {
		t.Fatal(err)
	}
	return d
}

func sameReport(t *testing.T, a, b Data) {
	t.Helper()
	cfg := config.Default()
	now := b.To
	ra, rb := Analyze(a, cfg, now), Analyze(b, cfg, now)
	if !reflect.DeepEqual(ra, rb) {
		t.Fatalf("cached read differs from a full read:\n cached: %+v\n full:   %+v", ra, rb)
	}
	nums := func(d Data) []int {
		var n []int
		for _, p := range d.Pulls {
			n = append(n, p.Number)
		}
		slices.Sort(n)
		return n
	}
	if !slices.Equal(nums(a), nums(b)) {
		t.Fatalf("pull requests differ: %v and %v", nums(a), nums(b))
	}
}

func history(f *fakeHost, now time.Time) {
	day := 24 * time.Hour
	for i := 1; i <= 30; i++ {
		created := now.Add(-time.Duration(i) * day)
		closed := created.Add(2 * time.Hour)
		f.add(i, created, closed, closed, "claude/t"+strconv.Itoa(i), "a.go", "f"+strconv.Itoa(i%3)+".go")
	}
	f.add(100, now.Add(-30*time.Hour), now.Add(-10*time.Hour), time.Time{}, "claude/open", "a.go")
	f.add(101, now.Add(-9*time.Hour), now.Add(-8*time.Hour), time.Time{}, "claude/open2", "a.go")
}

func TestSecondReadAsksOnlyForChanges(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	f := newFakeHost(t)
	history(f, now)
	var store Store
	c := store.For("o/r")
	from, to := now.Add(-7*24*time.Hour), now
	first := cachedRead(t, c, f, from, to)
	sameReport(t, first, fullRead(t, f, from, to))
	if got := f.count("files"); got < 8 {
		t.Fatalf("the first read made %d file calls, want one per pull request", got)
	}

	// Two pull requests open and one open pull request changes.
	f.add(102, now.Add(time.Minute), now.Add(time.Minute), time.Time{}, "claude/new1", "b.go")
	f.add(103, now.Add(2*time.Minute), now.Add(3*time.Minute), time.Time{}, "claude/new2", "b.go", "a.go")
	f.add(100, now.Add(-30*time.Hour), now.Add(4*time.Minute), time.Time{}, "claude/open", "a.go", "c.go")
	later := now.Add(10 * time.Minute)
	f.reset()
	second := cachedRead(t, c, f, later.Add(-7*24*time.Hour), later)
	if got := f.count("files"); got != 3 {
		t.Errorf("second read made %d file calls, want 3 (2 new and 1 changed pull request)", got)
	}
	if got := f.count("pulls"); got != 1 {
		t.Errorf("second read made %d list calls, want 1", got)
	}
	sameReport(t, second, fullRead(t, f, later.Add(-7*24*time.Hour), later))
}

func TestPeriodsShareOneList(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	f := newFakeHost(t)
	history(f, now)
	var store Store
	c := store.For("o/r")
	day := 24 * time.Hour
	// The widest period first: it reads everything once, the others cut it.
	cachedRead(t, c, f, now.Add(-14*day), now)
	f.reset()
	for _, days := range []time.Duration{7, 3} {
		from := now.Add(-days * day)
		got := cachedRead(t, c, f, from, now)
		sameReport(t, got, fullRead(t, f, from, now))
	}
	// (the full reads above are the fake's calls too, so count before them)
	f.reset()
	cachedRead(t, c, f, now.Add(-7*day), now)
	cachedRead(t, c, f, now.Add(-3*day), now)
	if f.count("files") != 0 {
		t.Errorf("periods read files again: %d calls", f.count("files"))
	}
	if f.count("pulls") != 2 {
		t.Errorf("each read lists changed pull requests once: got %d calls, want 2", f.count("pulls"))
	}
}

func TestWiderPeriodReadsInFull(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	f := newFakeHost(t)
	history(f, now)
	var store Store
	c := store.For("o/r")
	day := 24 * time.Hour
	cachedRead(t, c, f, now.Add(-3*day), now)
	got := cachedRead(t, c, f, now.Add(-14*day), now)
	sameReport(t, got, fullRead(t, f, now.Add(-14*day), now))
}

func TestFailedReadKeepsTheList(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	f := newFakeHost(t)
	history(f, now)
	var store Store
	c := store.For("o/r")
	from := now.Add(-7 * 24 * time.Hour)
	cachedRead(t, c, f, from, now)
	f.mu.Lock()
	f.failList = true
	f.mu.Unlock()
	if _, err := c.Basics(t.Context(), f, "o", "r", from, now, nil); err == nil {
		t.Fatal("want an error when the host fails")
	}
	f.mu.Lock()
	f.failList = false
	f.mu.Unlock()
	sameReport(t, cachedRead(t, c, f, from, now), fullRead(t, f, from, now))
}

func TestKeptListDropsLeastRecentlyUsed(t *testing.T) {
	t.Parallel()
	var s Store
	first := s.For("o/first")
	for i := range maxKeptRepos - 1 {
		s.For("o/r" + strconv.Itoa(i))
	}
	if s.For("o/first") != first {
		t.Fatal("a kept repository should come back as the same list")
	}
	s.For("o/new") // full: drops o/r0, the least recently used
	if _, ok := s.repos["o/r0"]; ok {
		t.Error("o/r0 was used least recently and should be dropped")
	}
	if s.For("o/first") != first {
		t.Error("o/first was used lately and should be kept")
	}
	if len(s.repos) != maxKeptRepos {
		t.Errorf("kept %d repositories, want %d", len(s.repos), maxKeptRepos)
	}
}

func TestKeptListIsBounded(t *testing.T) {
	t.Parallel()
	var s Store
	for i := range maxKeptRepos + 20 {
		s.For("o/r" + strconv.Itoa(i))
	}
	if len(s.repos) > maxKeptRepos {
		t.Errorf("kept %d repositories, cap is %d", len(s.repos), maxKeptRepos)
	}
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	old := now.Add(-40 * 24 * time.Hour)
	c := &Cache{pulls: map[int]*kept{
		1: {pr: Pull{Change: codehost.Change{Number: 1, Closed: old}}},
		2: {pr: Pull{Change: codehost.Change{Number: 2}}},
	}}
	c.evict(now)
	if _, ok := c.pulls[1]; ok || len(c.pulls) != 1 {
		t.Errorf("a pull request closed 40 days ago should be dropped: %v", c.pulls)
	}
}

// pathHost is a Host that also has the cheap paths read: replay uses it, and
// never ChangeFiles, which would cost a second read on the host.
type pathHost struct{ *fakeHost }

func (h pathHost) ChangedPaths(_ context.Context, _ string, n int) ([]string, error) {
	h.note("paths")
	return []string{"p" + strconv.Itoa(n) + ".go"}, nil
}

func TestCheapPathsReadIsPreferred(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 21, 12, 0, 0, 0, time.UTC)
	f := newFakeHost(t)
	f.add(1, now.Add(-2*time.Hour), now.Add(-time.Hour), time.Time{}, "claude/a", "ignored.go")
	d, err := Fetch(t.Context(), pathHost{f}, "o", "r", now.Add(-24*time.Hour), now, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Pulls) != 1 || !slices.Equal(d.Pulls[0].Files, []string{"p1.go"}) {
		t.Fatalf("pulls = %+v", d.Pulls)
	}
	if f.count("paths") != 1 || f.count("files") != 0 {
		t.Errorf("paths reads %d, ChangeFiles reads %d; want 1 and 0", f.count("paths"), f.count("files"))
	}
}

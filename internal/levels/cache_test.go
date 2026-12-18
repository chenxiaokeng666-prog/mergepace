package levels

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

// counter is a shared settings version counter, as the database keeps it
// for every server copy.
type counter struct {
	mu    sync.Mutex
	v     int64
	reads int
	fail  bool
}

func (c *counter) read() (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	if c.fail {
		return 0, errors.New("database down")
	}
	return c.v, nil
}

func (c *counter) bump() {
	c.mu.Lock()
	c.v++
	c.mu.Unlock()
}

func (c *counter) now() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.v
}

// get is a reader: the kept value, or one read now (the counter first,
// then the rows: value).
func get(c *Cache[string], db *counter, key string, value func() string) string {
	if v, ok := c.Get(key); ok {
		return v
	}
	gen := c.Generation()
	ver, _ := db.read()
	v := value()
	c.Put(key, v, ver, gen)
	return v
}

// A change made on one copy is used by another within CheckEvery, and at
// once by the copy that made it.
func TestCacheChangeReachesOtherCopy(t *testing.T) {
	t.Parallel()

	db := &counter{}
	rows := "strict"
	value := func() string { return rows }
	var a, b Cache[string]
	start := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	for _, c := range []*Cache[string]{&a, &b} {
		if !c.Check(start, db.read, nil) {
			t.Fatal("not fresh after the first read")
		}
		if got := get(c, db, "r1", value); got != "strict" {
			t.Fatalf("first read = %q", got)
		}
	}

	// Copy a saves a change: the rows and the counter move, a drops its own.
	rows = "loose"
	db.bump()
	a.Changed()
	if got := get(&a, db, "r1", value); got != "loose" {
		t.Fatalf("copy that saved = %q, want the change at once", got)
	}

	// Copy b keeps its entry until the counter is read again.
	now := start.Add(CheckEvery - time.Second)
	if !b.Check(now, db.read, nil) {
		t.Fatal("not fresh before CheckEvery")
	}
	if got := get(&b, db, "r1", value); got != "strict" {
		t.Fatalf("other copy before CheckEvery = %q (reads the counter only every CheckEvery)", got)
	}
	now = start.Add(CheckEvery)
	moved := 0
	if !b.Check(now, db.read, func() error { moved++; return nil }) {
		t.Fatal("not fresh after CheckEvery")
	}
	if moved != 1 {
		t.Errorf("moved ran %d times, want 1", moved)
	}
	if got := get(&b, db, "r1", value); got != "loose" {
		t.Fatalf("other copy after CheckEvery = %q, want the change", got)
	}

	// The counter didn't move: entries are kept, moved doesn't run.
	if !b.Check(now.Add(CheckEvery), db.read, func() error { moved++; return nil }) || moved != 1 {
		t.Fatalf("an unmoved counter ran moved (%d)", moved)
	}
	if b.Len() != 1 {
		t.Errorf("entries after an unmoved check = %d, want 1", b.Len())
	}
}

// A reader reads the counter before the rows: a read whose version is
// older than the counter as last seen isn't kept, so an entry is never
// newer than its version.
func TestCacheCounterBeforeRows(t *testing.T) {
	t.Parallel()

	db := &counter{}
	var c Cache[string]
	start := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	c.Check(start, db.read, nil)

	// A read takes the version (0), then a change lands on another copy
	// and this copy notices it before the read finishes.
	gen := c.Generation()
	ver, _ := db.read()
	db.bump()
	c.Check(start.Add(CheckEvery), db.read, nil)
	c.Put("r1", "old", ver, gen)
	if _, ok := c.Get("r1"); ok {
		t.Fatal("a read from before the counter moved was kept")
	}

	// Same version, but begun before the drop: not kept either.
	db.bump()
	gen = c.Generation()
	c.Check(start.Add(2*CheckEvery), db.read, nil)
	c.Put("r1", "old", db.now(), gen)
	if _, ok := c.Get("r1"); ok {
		t.Fatal("a read begun before a drop was kept")
	}

	// A read begun after: kept.
	if got := get(&c, db, "r1", func() string { return "new" }); got != "new" {
		t.Fatalf("read = %q", got)
	}
	if v, ok := c.Get("r1"); !ok || v != "new" {
		t.Fatalf("kept = %q, %v", v, ok)
	}
}

// At most max entries are kept; the least recently used go first.
func TestCacheLRULimit(t *testing.T) {
	t.Parallel()

	c := Cache[string]{max: 3}
	gen := c.Generation()
	for i := range 3 {
		c.Put(fmt.Sprint(i), "v", 0, gen)
	}
	c.Get("0") // used last now: "1" is the least recently used
	c.Put("3", "v", 0, gen)
	if c.Len() != 3 {
		t.Fatalf("len = %d, want 3", c.Len())
	}
	if _, ok := c.Get("1"); ok {
		t.Error("the least recently used entry was kept")
	}
	for _, k := range []string{"0", "2", "3"} {
		if _, ok := c.Get(k); !ok {
			t.Errorf("%s dropped", k)
		}
	}
	c.Put("3", "w", 0, gen) // an update doesn't grow it
	if v, _ := c.Get("3"); v != "w" || c.Len() != 3 {
		t.Errorf("update = %q, len %d", v, c.Len())
	}

	// The default limit is CacheMax.
	var d Cache[int]
	for i := range CacheMax + 5 {
		d.Put(fmt.Sprint(i), i, 0, 0)
	}
	if d.Len() != CacheMax {
		t.Errorf("default limit kept %d, want %d", d.Len(), CacheMax)
	}
	if _, ok := d.Get("4"); ok {
		t.Error("the oldest entries were kept past CacheMax")
	}
}

// When the counter can't be read, or moved fails, the version isn't taken
// and it's tried again; past Stale nothing is fresh (fail closed), and a
// copy that never read it isn't fresh.
func TestCacheCheckFailsClosed(t *testing.T) {
	t.Parallel()

	db := &counter{fail: true}
	var c Cache[string]
	start := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	if c.Check(start, db.read, nil) {
		t.Fatal("fresh before any read worked")
	}
	db.fail = false
	if c.Check(start.Add(time.Second), db.read, nil) {
		t.Fatal("read again before CheckEvery")
	}
	if !c.Check(start.Add(CheckEvery), db.read, nil) {
		t.Fatal("not fresh after a read worked")
	}
	c.Put("r1", "v", 0, c.Generation())

	// moved fails: the version isn't taken, entries stay until it works.
	db.bump()
	failMoved := func() error { return errors.New("pending unread") }
	at := start.Add(2 * CheckEvery)
	c.Check(at, db.read, failMoved)
	c.Put("r2", "stale", 0, c.Generation()) // the version as last taken is still 0
	reads := db.reads
	at = at.Add(CheckEvery)
	moved := 0
	c.Check(at, db.read, func() error { moved++; return nil })
	if db.reads != reads+1 || moved != 1 {
		t.Fatalf("after moved failed: reads %d→%d, moved %d; want tried again", reads, db.reads, moved)
	}
	if c.Len() != 0 {
		t.Errorf("entries kept after the counter moved: %d", c.Len())
	}

	// The database goes away: fresh until Stale, then not.
	db.fail = true
	last := at
	for at = last.Add(CheckEvery); at.Sub(last) <= Stale; at = at.Add(CheckEvery) {
		if !c.Check(at, db.read, nil) {
			t.Fatalf("not fresh %s after the last read", at.Sub(last))
		}
	}
	if c.Check(at, db.read, nil) {
		t.Fatalf("fresh %s after the last read worked", at.Sub(last))
	}

	// Reset: as at start, nothing fresh until read again.
	db.fail = false
	c.Reset()
	c.mu.Lock()
	checked := c.checkedAt
	c.mu.Unlock()
	if !checked.IsZero() {
		t.Fatal("Reset kept the last read")
	}
	if !c.Check(at, db.read, nil) {
		t.Fatal("not fresh after Reset and a read")
	}
}

// Only one caller reads the counter at a time; the others go on with what
// was last read.
func TestCacheCheckOneAtATime(t *testing.T) {
	t.Parallel()

	db := &counter{}
	var c Cache[string]
	start := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	c.Check(start, db.read, nil)
	db.bump()
	in, out := make(chan struct{}), make(chan struct{})
	slow := func() (int64, error) { close(in); <-out; return db.read() }
	done := make(chan bool)
	go func() { done <- c.Check(start.Add(CheckEvery), slow, nil) }()
	<-in
	reads := db.reads
	if !c.Check(start.Add(CheckEvery), db.read, nil) || db.reads != reads {
		t.Fatal("a second caller read the counter while one was under way")
	}
	close(out)
	if !<-done {
		t.Fatal("not fresh after the slow read")
	}
}

// While told of changes (Listening) the counter is read every
// CheckBackstop, a notice (Wake) makes the next Check read it at once, and
// a read is trusted for StaleListening. When the notices stop, the short
// CheckEvery and Stale hold again (#3510).
func TestCacheListening(t *testing.T) {
	t.Parallel()
	db := &counter{}
	var c Cache[string]
	start := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	c.Listening(true)
	if !c.Check(start, db.read, nil) || db.reads != 1 {
		t.Fatalf("first Check: reads %d, want 1", db.reads)
	}
	// No notice: not read again before CheckBackstop.
	c.Check(start.Add(CheckBackstop-time.Second), db.read, nil)
	if db.reads != 1 {
		t.Fatalf("read again before CheckBackstop (%d reads)", db.reads)
	}
	// A notice: read at once, and the change is seen.
	db.bump()
	c.Wake()
	moved := 0
	c.Check(start.Add(2*time.Second), db.read, func() error { moved++; return nil })
	if db.reads != 2 || moved != 1 {
		t.Fatalf("after Wake: reads %d, moved %d; want 2 and 1", db.reads, moved)
	}
	// A read stays trusted for StaleListening, not longer.
	db.fail = true
	if !c.Check(start.Add(StaleListening), db.read, nil) {
		t.Fatal("not trusted within StaleListening of the last good read")
	}
	if c.Check(start.Add(2*time.Second+StaleListening+time.Second), db.read, nil) {
		t.Fatal("trusted past StaleListening")
	}
	// The notices stop: the short interval and Stale hold again, and the
	// next Check reads at once.
	db.fail = false
	c.Listening(false)
	at := start.Add(10 * time.Minute)
	before := db.reads
	if !c.Check(at, db.read, nil) || db.reads != before+1 {
		t.Fatalf("after Listening(false): reads %d, want one more", db.reads-before)
	}
	c.Check(at.Add(CheckEvery), db.read, nil)
	if db.reads != before+2 {
		t.Fatalf("not read every CheckEvery without notices (%d reads)", db.reads-before)
	}
	if c.Check(at.Add(CheckEvery+Stale+time.Second), func() (int64, error) { return 0, errors.New("down") }, nil) {
		t.Fatal("trusted past Stale without notices")
	}
}

// A caller that comes while the first read is under way gets that read's
// answer, not "nothing decided": a page and a background check both reading
// a fresh copy's settings at once must not hide the settings from the page.
func TestCacheCheckWaitsForTheReadUnderWay(t *testing.T) {
	t.Parallel()

	var c Cache[string]
	start := time.Date(2026, 11, 19, 9, 0, 0, 0, time.UTC)
	started, release := make(chan struct{}), make(chan struct{})
	first := make(chan bool, 1)
	go func() {
		first <- c.Check(start, func() (int64, error) {
			close(started)
			<-release
			return 1, nil
		}, nil)
	}()
	<-started
	second := make(chan bool, 1)
	go func() {
		second <- c.Check(start, func() (int64, error) { return 1, nil }, nil)
	}()
	close(release)
	if !<-first || !<-second {
		t.Fatal("a caller during the first read isn't told the copy is fresh")
	}
}

// A page's wait for a read under way is the one it passes to CheckWithin,
// not CheckWait: a page on a busy runner must keep waiting past CheckWait.
// The wait timer is replaced, so the test fires it itself, with no sleeps.
func TestCacheCheckWithinUsesTheGivenWait(t *testing.T) {
	old := waitTimer
	t.Cleanup(func() { waitTimer = old })

	start := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		wait time.Duration
		// fire decides how the wait ends: true when the timer fires first,
		// false when the read finishes first.
		fire bool
		want bool
	}{
		{"minute wait outlasts the read", time.Minute, false, true},
		{"short wait gives up while the read is under way", time.Millisecond, true, false},
	}
	for _, tc := range cases {
		var c Cache[string]
		started, release := make(chan struct{}), make(chan struct{})
		waits := make(chan time.Duration, 1)
		fire := make(chan time.Time)
		waitTimer = func(d time.Duration) (<-chan time.Time, func()) {
			waits <- d
			return fire, func() {}
		}
		first := make(chan bool, 1)
		go func() {
			first <- c.Check(start, func() (int64, error) {
				close(started)
				<-release
				return 1, nil
			}, nil)
		}()
		<-started
		second := make(chan bool, 1)
		go func() {
			second <- c.CheckWithin(start, tc.wait, func() (int64, error) { return 1, nil }, nil)
		}()
		if got := <-waits; got != tc.wait {
			t.Fatalf("%s: the caller waited %v, want the wait it was given, %v", tc.name, got, tc.wait)
		}
		if tc.fire {
			// The second caller answers while the read is still under way;
			// only then does the read finish.
			fire <- start
			if got := <-second; got != tc.want {
				t.Fatalf("%s: second caller got %v, want %v", tc.name, got, tc.want)
			}
			close(release)
		} else {
			close(release)
			if got := <-second; got != tc.want {
				t.Fatalf("%s: second caller got %v, want %v", tc.name, got, tc.want)
			}
		}
		if !<-first {
			t.Fatalf("%s: the first caller isn't told the copy is fresh", tc.name)
		}
	}
}

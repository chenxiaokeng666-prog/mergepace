package levels

import (
	"container/list"
	"sync"
	"time"
)

// The effective settings cache (docs/design/projects/README.md, "Cache and
// server copies").
const (
	// CacheMax bounds the effective settings a Cache keeps, one per
	// repository; the least recently used go first.
	CacheMax = 10000
	// CheckEvery is how often a Cache reads the settings version counter: a
	// change made on another server copy is used within about this long.
	CheckEvery = 10 * time.Second
	// Stale is how old the last version read that worked may be for kept
	// settings to be used. Past it (the database can't be reached), nothing
	// is decided on them: they may have changed meanwhile.
	Stale = 60 * time.Second
	// CheckBackstop is how often a Cache reads the counter while the copy
	// is told of changes (Listening): the read only makes up for a notice
	// that was lost.
	CheckBackstop = time.Minute
	// StaleListening is Stale while told of changes: three backstop reads
	// may fail before nothing is decided on kept settings.
	StaleListening = 3 * CheckBackstop
	// CheckWait is how long a page's Check waits for a read under way when
	// nothing has been read yet: the answer is that read's, not "nothing
	// decided".
	CheckWait = 2 * time.Second
)

// Cache keeps effective settings per repository with the settings version
// they were read at, for one server copy. Its zero value is ready to use.
//
// A reader takes Generation, reads the counter before the rows (as
// store.DB.ReadChain does), resolves them and gives the result to Put with
// that version and generation. Each copy calls Check before deciding on
// kept settings: every CheckEvery it reads the counter again and drops
// everything kept when it moved, so a change made on another copy is used
// within CheckEvery. The copy that made a change calls Changed, so it uses
// the change at once. Nothing is resolved ahead: after a change at an
// organization with many repositories, each is read again when it is next
// needed, one by one.
type Cache[V any] struct {
	mu sync.Mutex
	// max bounds entries (0: CacheMax); tests set it lower.
	max int
	// version is the counter as last read; checkedAt when that read worked
	// (zero: never yet), triedAt when one was last tried, trying while one
	// is under way.
	version   int64
	checkedAt time.Time
	triedAt   time.Time
	trying    bool
	// done is closed when the read under way ends (nil: none under way).
	done chan struct{}
	// listening: this copy is told when the counter moves (Wake), so it
	// reads it every CheckBackstop and trusts a read for StaleListening.
	listening bool
	// entries are the kept values by key, in lru (front: used last).
	entries map[string]*list.Element
	lru     *list.List
	// gen is bumped by every drop (Changed, or the counter moving): a read
	// that began before one isn't kept (Put), so it can't bring back values
	// the change replaced.
	gen uint64
}

type cacheEntry[V any] struct {
	key string
	val V
}

// Get is the value kept for key, marking it used last.
func (c *Cache[V]) Get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.entries[key]
	if !ok {
		var zero V
		return zero, false
	}
	c.lru.MoveToFront(el)
	return el.Value.(*cacheEntry[V]).val, true
}

// Generation is the count of drops so far: a read takes it before it
// starts (before it reads the counter), and gives it to Put.
func (c *Cache[V]) Generation() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.gen
}

// Put keeps v for key, read at settings version version by a read that
// began at generation gen. A read from before the counter as last seen
// moved isn't kept, as it may be older than a change already noticed; nor
// one that began before a drop (Changed), which it may not include. When
// full, the least recently used entry goes first.
func (c *Cache[V]) Put(key string, v V, version int64, gen uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if version < c.version || gen != c.gen {
		return
	}
	if c.entries == nil {
		c.entries, c.lru = map[string]*list.Element{}, list.New()
	}
	if el, ok := c.entries[key]; ok {
		el.Value.(*cacheEntry[V]).val = v
		c.lru.MoveToFront(el)
		return
	}
	max := c.max
	if max <= 0 {
		max = CacheMax
	}
	for c.lru.Len() >= max {
		old := c.lru.Back()
		c.lru.Remove(old)
		delete(c.entries, old.Value.(*cacheEntry[V]).key)
	}
	c.entries[key] = c.lru.PushFront(&cacheEntry[V]{key: key, val: v})
}

// Len is the number of entries kept.
func (c *Cache[V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}

// Changed drops everything kept, after a change made on this copy: the
// change is used at once, not after the next Check.
func (c *Cache[V]) Changed() {
	c.mu.Lock()
	c.dropLocked()
	c.mu.Unlock()
}

// Wake makes the next Check read the counter now: another copy said it
// moved (a notice on the "changed" channel, store.ChangedSettings).
func (c *Cache[V]) Wake() {
	c.mu.Lock()
	c.triedAt = time.Time{}
	c.mu.Unlock()
}

// Listening says whether this copy is told when the counter moves. While
// it is, the counter is read every CheckBackstop and a read is trusted for
// StaleListening; when it is not (the connection that carries the notices
// is lost), CheckEvery and Stale hold again (fail closed). Saying it is
// again wakes the cache, as a notice may have been missed meanwhile.
func (c *Cache[V]) Listening(on bool) {
	c.mu.Lock()
	c.listening = on
	if on {
		c.triedAt = time.Time{}
	}
	c.mu.Unlock()
}

// Reset drops everything kept and forgets the counter, as when this copy
// starts: nothing is fresh until Check reads it again.
func (c *Cache[V]) Reset() {
	c.mu.Lock()
	c.dropLocked()
	c.version, c.checkedAt, c.triedAt = 0, time.Time{}, time.Time{}
	c.mu.Unlock()
}

func (c *Cache[V]) dropLocked() {
	c.entries, c.lru = nil, nil
	c.gen++
}

// Check reads the settings version counter with read when CheckEvery has
// passed since the last try (one caller at a time; the others go on with
// what was last read). When the counter moved, or this is the first read
// that works, moved runs before the new version is taken (nil: nothing to
// run), and then everything kept is dropped. An error from read or moved
// leaves the version as it was, so the next Check tries again.
//
// It reports whether the last read that worked is at most Stale old at
// now: when it isn't, nothing may be decided on kept settings, or on any
// read, as the counter may have moved meanwhile. When no read has worked
// yet and one is under way, Check waits up to CheckWait for it, so a
// caller at the first read isn't told "nothing decided" by a read that is
// about to work (CheckWithin gives that wait).
func (c *Cache[V]) Check(now time.Time, read func() (int64, error), moved func() error) bool {
	return c.CheckWithin(now, CheckWait, read, moved)
}

// waitTimer starts the timer for a caller's wait on a read under way. Tests
// replace it to fire the wait themselves instead of sleeping.
var waitTimer = func(d time.Duration) (<-chan time.Time, func()) {
	t := time.NewTimer(d)
	return t.C, func() { t.Stop() }
}

// CheckWithin is Check with the wait for a read under way given: a page
// passes its patient wait (pageWait(CheckWait)), so a page on a busy runner
// isn't told "nothing decided" while the read is still going.
func (c *Cache[V]) CheckWithin(now time.Time, wait time.Duration, read func() (int64, error), moved func() error) bool {
	c.mu.Lock()
	every := CheckEvery
	if c.listening {
		every = CheckBackstop
	}
	due := !c.trying && (c.triedAt.IsZero() || now.Sub(c.triedAt) >= every)
	if due {
		c.trying, c.triedAt = true, now
		c.done = make(chan struct{})
	}
	var underWay chan struct{}
	if !due && c.trying && c.checkedAt.IsZero() {
		underWay = c.done
	}
	c.mu.Unlock()
	if due {
		v, err := read()
		c.mu.Lock()
		hasMoved := err == nil && (v != c.version || c.checkedAt.IsZero())
		c.mu.Unlock()
		if hasMoved && moved != nil {
			err = moved()
		}
		c.mu.Lock()
		c.trying = false
		if err == nil {
			if hasMoved {
				c.dropLocked()
			}
			c.version, c.checkedAt = v, now
		}
		close(c.done)
		c.done = nil
		c.mu.Unlock()
	}
	if underWay != nil {
		fire, stop := waitTimer(wait)
		select {
		case <-underWay:
		case <-fire:
		}
		stop()
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	stale := Stale
	if c.listening {
		stale = StaleListening
	}
	return !c.checkedAt.IsZero() && now.Sub(c.checkedAt) <= stale
}

package listcache

import (
	"container/list"
	"sync"
)

// LRU is a bounded map that keeps the most recently used entries. Keys
// belong to groups (for example one installation, chosen by the caller's
// group function). Each group may hold at most its share, so one big group
// filling up only evicts its own entries and never another group's. When
// the total cap is reached, the least recently used entry of the biggest
// group goes first. The entry just stored is never the one evicted, so a
// cache with room for one entry is never left empty. Safe for many
// goroutines.
type LRU[K comparable, V any] struct {
	total, share int
	group        func(K) string

	mu     sync.Mutex
	items  map[K]*list.Element
	groups map[string]*list.List // front = most recently used
	seq    uint64
}

type lruEntry[K comparable, V any] struct {
	key   K
	val   V
	group string
	used  uint64 // order of last use, to break ties between groups
}

// NewLRU returns a cache of at most total entries, at most share of them
// in one group. total below 1 counts as 1, and share is limited to
// 1..total. group maps a key to its group; nil puts every key in one group.
func NewLRU[K comparable, V any](total, share int, group func(K) string) *LRU[K, V] {
	if total < 1 {
		total = 1
	}
	if share < 1 || share > total {
		share = total
	}
	if group == nil {
		group = func(K) string { return "" }
	}
	return &LRU[K, V]{
		total:  total,
		share:  share,
		group:  group,
		items:  map[K]*list.Element{},
		groups: map[string]*list.List{},
	}
}

// Get returns the value for key and marks it recently used.
func (c *LRU[K, V]) Get(key K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	el, ok := c.items[key]
	if !ok {
		var zero V
		return zero, false
	}
	e := c.touch(el)
	return e.val, true
}

// Put stores val for key and marks it recently used, evicting as needed.
func (c *LRU[K, V]) Put(key K, val V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.touch(el).val = val
		return
	}
	g := c.group(key)
	gl := c.groups[g]
	if gl != nil && gl.Len() >= c.share {
		c.removeElement(gl.Back())
	}
	if len(c.items) >= c.total {
		if big := c.biggest(); big != nil {
			c.removeElement(big.Back())
		}
	}
	if gl = c.groups[g]; gl == nil {
		gl = list.New()
		c.groups[g] = gl
	}
	c.seq++
	c.items[key] = gl.PushFront(&lruEntry[K, V]{key: key, val: val, group: g, used: c.seq})
}

// Delete removes key, if present.
func (c *LRU[K, V]) Delete(key K) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if el, ok := c.items[key]; ok {
		c.removeElement(el)
	}
}

// DeleteFunc removes every entry whose key del reports true for. del runs
// with the cache locked, so it must not call back into the cache.
func (c *LRU[K, V]) DeleteFunc(del func(K) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, el := range c.items {
		if del(k) {
			c.removeElement(el)
		}
	}
}

// Range calls f for each entry, in no set order, until f returns false.
// It doesn't mark entries used. f runs with the cache locked, so it must
// not call back into the cache.
func (c *LRU[K, V]) Range(f func(K, V) bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for k, el := range c.items {
		if !f(k, el.Value.(*lruEntry[K, V]).val) {
			return
		}
	}
}

// Len returns the number of entries.
func (c *LRU[K, V]) Len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func (c *LRU[K, V]) touch(el *list.Element) *lruEntry[K, V] {
	e := el.Value.(*lruEntry[K, V])
	c.seq++
	e.used = c.seq
	c.groups[e.group].MoveToFront(el)
	return e
}

func (c *LRU[K, V]) removeElement(el *list.Element) {
	e := el.Value.(*lruEntry[K, V])
	gl := c.groups[e.group]
	gl.Remove(el)
	if gl.Len() == 0 {
		delete(c.groups, e.group)
	}
	delete(c.items, e.key)
}

// biggest returns the group with the most entries; on a tie, the one whose
// least recently used entry is oldest.
func (c *LRU[K, V]) biggest() *list.List {
	var best *list.List
	for _, gl := range c.groups {
		if best == nil || gl.Len() > best.Len() ||
			(gl.Len() == best.Len() && gl.Back().Value.(*lruEntry[K, V]).used < best.Back().Value.(*lruEntry[K, V]).used) {
			best = gl
		}
	}
	return best
}

package web

import (
	"container/list"
	"crypto/sha256"
	"strconv"
	"strings"
	"sync"

	"github.com/mergepace/mergepace/internal/mergerule"
)

// riskyCountMax caps the risky-file counts kept (riskyCounts): the least
// recently used one goes first.
const riskyCountMax = 64

// riskyCounts keeps the last risky-file counts "Set for you › Risky files"
// worked out, per repository, tree (its commit and what was kept of it)
// and risky-files list in force, so building the Rules page again costs
// nothing until one of them changes.
type riskyCounts struct {
	mu    sync.Mutex
	order list.List // of *riskyCountEntry, most recently used first
	byKey map[riskyCountKey]*list.Element
}

type riskyCountKey struct {
	repo, tree string
	policy     [32]byte
}

type riskyCountEntry struct {
	key riskyCountKey
	n   int
}

// count is how many of t's kept files policy's risky-files list matches,
// from the cache when it was worked out for the same repository, tree and
// list.
func (c *riskyCounts) count(repo string, t *pickerTree, policy mergerule.Policy) int {
	if t.Commit == "" { // no way to tell trees apart: don't keep it
		return policy.RiskyFiles(t.Files)
	}
	h := sha256.New()
	for _, p := range policy.RiskyPaths() {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	key := riskyCountKey{
		repo: strings.ToLower(repo),
		tree: t.Commit + "\x00" + strconv.Itoa(len(t.Files)) + "\x00" + strconv.Itoa(t.AllFiles) + "\x00" + strconv.FormatBool(t.Complete),
	}
	h.Sum(key.policy[:0])

	c.mu.Lock()
	if e, ok := c.byKey[key]; ok {
		c.order.MoveToFront(e)
		n := e.Value.(*riskyCountEntry).n
		c.mu.Unlock()
		return n
	}
	c.mu.Unlock()

	// Worked out without the lock: two page views at once may both count,
	// and both get the same answer.
	n := policy.RiskyFiles(t.Files)

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.byKey == nil {
		c.byKey = map[riskyCountKey]*list.Element{}
	}
	if e, ok := c.byKey[key]; ok {
		c.order.MoveToFront(e)
		return n
	}
	c.byKey[key] = c.order.PushFront(&riskyCountEntry{key: key, n: n})
	for c.order.Len() > riskyCountMax {
		last := c.order.Back()
		c.order.Remove(last)
		delete(c.byKey, last.Value.(*riskyCountEntry).key)
	}
	return n
}

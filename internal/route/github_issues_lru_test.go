package route

import (
	"strconv"
	"testing"
	"time"
)

// With the cache full of one organization's answers, another's answer read
// a moment ago is still known, and a stale one still expires (#3508).
func TestWriterCacheEvictsPerOrganization(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	c := &WriterCache{Now: func() time.Time { return at }}
	host := hostKey("https://api.example")
	other := writerKey{host: host, owner: "acme", name: "app", login: "ann"}
	c.put(other, true)
	for i := range writerCacheMax + 10 {
		c.put(writerKey{host: host, owner: "big", name: "one", login: "u" + strconv.Itoa(i)}, true)
	}
	if w, ok := c.get(other); !ok || !w {
		t.Fatal("another organization's answer was dropped")
	}
	if c.m.Len() != writerCacheMax {
		t.Fatalf("len = %d, want %d", c.m.Len(), writerCacheMax)
	}
	at = at.Add(writerCacheFor)
	if _, ok := c.get(other); ok {
		t.Fatal("a stale answer was still kept")
	}
}

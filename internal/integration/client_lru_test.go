package integration

import (
	"net/http"
	"strconv"
	"testing"
	"time"
)

// With the marks full, a host still limited stays limited after one more
// host is added: the host seen longest ago goes, not everything (#3508).
func TestLimitedMarksEvictOldestFirst(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	c := &Client{Now: func() time.Time { return now }}
	reset := now.Add(time.Hour)
	resp := &Response{Status: http.StatusTooManyRequests, Header: http.Header{"Retry-After": {"3600"}}}
	for i := 0; i < maxLimited; i++ {
		c.noteLimit("test", "h"+strconv.Itoa(i), resp)
	}
	// h1 was seen most recently before the new host; h0 is the oldest.
	if _, ok := c.limitedUntil("h1"); !ok {
		t.Fatal("h1 should be limited")
	}
	c.noteLimit("test", "new", resp)
	if until, ok := c.limitedUntil("h1"); !ok || !until.Equal(reset) {
		t.Fatalf("a host still limited lost its mark: %v %v", until, ok)
	}
	if _, ok := c.limitedUntil("new"); !ok {
		t.Fatal("the new host was not marked")
	}
	if _, ok := c.limitedUntil("h0"); ok {
		t.Fatal("the host seen longest ago was kept")
	}
	if c.limited.Len() != maxLimited {
		t.Fatalf("len = %d, want %d", c.limited.Len(), maxLimited)
	}
}

// The budget numbers evict oldest first too.
func TestBudgetMarksEvictOldestFirst(t *testing.T) {
	t.Parallel()
	c := &Client{}
	h := http.Header{}
	h.Set("RateLimit-Limit", "100")
	h.Set("RateLimit-Remaining", "5")
	h.Set("RateLimit-Reset", "60")
	for i := 0; i < maxLimited; i++ {
		c.noteBudget("h"+strconv.Itoa(i), h)
	}
	c.noteBudget("new", h)
	if _, ok := c.budget.Get("h1"); !ok {
		t.Fatal("a recent host lost its numbers")
	}
	if _, ok := c.budget.Get("h0"); ok {
		t.Fatal("the oldest host was kept")
	}
	if c.budget.Len() != maxLimited {
		t.Fatalf("len = %d", c.budget.Len())
	}
}

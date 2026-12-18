package github

import (
	"context"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// An outage then a recovery shows as one state change each way: working,
// unavailable (said once, with when and why), working again. While it is
// backed off no call is sent, and the clock is a fake one: nothing sleeps.
func TestStatusOutageThenRecovery(t *testing.T) {
	t.Parallel()
	var down atomic.Bool
	c, n, _ := sharedFake(t, func(w http.ResponseWriter, r *http.Request, _ int32) {
		if down.Load() {
			http.Error(w, `{"message":"Server Error"}`, http.StatusBadGateway)
			return
		}
		io.WriteString(w, repoJSON)
	})
	var clock atomic.Int64
	start := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	clock.Store(start.UnixNano())
	c.Now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	ctx := integration.WithCaller(context.Background(), "page")

	if st := c.Status(); st.State != integration.Working || c.RetryIn() != 0 {
		t.Fatalf("before any call: %+v", st)
	}
	if _, err := c.GetRepo(ctx, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if st := c.Status(); st.State != integration.Working {
		t.Fatalf("after an answer: %+v", st)
	}

	down.Store(true)
	if _, err := c.GetRepo(ctx, "acme", "app"); err == nil {
		t.Fatal("a 502 answered")
	}
	st := c.Status()
	if st.State != integration.Unavailable || !st.Since.Equal(start) || st.Reason != "answered 502" {
		t.Fatalf("after the outage: %+v", st)
	}
	if c.RetryIn() != 0 {
		t.Fatal("a backoff after the first failure")
	}
	// A second failure in a row backs off; calls are still sent (one
	// failing endpoint must not hold up every other read).
	sent := n.Load()
	if _, err := c.GetRepo(ctx, "acme", "app"); err == nil || n.Load() == sent {
		t.Fatalf("the second call wasn't sent while GitHub is failing: %v", err)
	}
	if c.RetryIn() <= 0 {
		t.Fatal("no backoff after repeated failures")
	}

	down.Store(false)
	clock.Add(int64(integration.LongestBackoff + time.Minute))
	if c.RetryIn() != 0 {
		t.Fatalf("still backed off after %v", integration.LongestBackoff)
	}
	if _, err := c.GetRepo(ctx, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if st := c.Status(); st.State != integration.Working || c.RetryIn() != 0 {
		t.Fatalf("after recovery: %+v", st)
	}
}

// A Health given to the client is the one it records in.
func TestStatusUsesGivenHealth(t *testing.T) {
	t.Parallel()
	h := &integration.Health{}
	c := &Client{Health: h}
	at := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	h.Record(healthName, "api.github.com", at, time.Second, "answered 503")
	if st := c.Status(); st.State != integration.Unavailable || st.Reason != "answered 503" {
		t.Fatalf("got %+v", st)
	}
}

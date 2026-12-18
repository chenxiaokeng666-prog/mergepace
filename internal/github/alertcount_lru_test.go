package github

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// With the cache full of one organization's repositories, another
// organization's kept alert counts stay: its next read makes no call.
func TestAlertCountsEvictPerOrganization(t *testing.T) {
	t.Parallel()
	h := &alertsHost{n: 3, reads: map[string]int{}}
	srv := githubtest.NewServer(t, http.HandlerFunc(h.serve))
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Now: func() time.Time { return now }}
	ctx := context.Background()
	if _, err := c.OpenSecurityAlerts(ctx, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	before := h.total()
	if before != 2 {
		t.Fatalf("first read made %d calls, want 2", before)
	}
	st := &c.kept().alerts
	st.mu.Lock()
	for i := range alertsKeptMax + 10 {
		st.lru().Put(c.alertsKey("big", fmt.Sprintf("repo%d", i)), map[string]alertKindAnswer{"dependabot": {upTo: 1, at: now}})
	}
	n := st.lru().Len()
	st.mu.Unlock()
	if n > alertsKeptMax {
		t.Fatalf("cache holds %d entries, want at most %d", n, alertsKeptMax)
	}
	if _, err := c.OpenSecurityAlerts(ctx, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if got := h.total(); got != before {
		t.Fatalf("acme/app was read again after another organization filled the cache: %d calls, want %d", got, before)
	}
}

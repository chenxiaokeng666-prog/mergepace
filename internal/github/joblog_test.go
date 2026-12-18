package github

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// #6640: a job's log is read from where GitHub's redirect points, without
// GitHub's token, and only its end comes back, starting at a whole line. A
// job with no log (404) is ErrNoJobLog. Not parallel: it swaps jobLogStore.
func TestJobLogEnd(t *testing.T) {
	var log bytes.Buffer
	for i := range 5000 {
		fmt.Fprintf(&log, "2026-12-15T10:00:00.0000000Z line %d\n", i)
	}
	log.WriteString("2026-12-15T10:00:01.0000000Z ##[error]Process completed with exit code 1.\n")
	var authSeen atomic.Bool
	store := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			authSeen.Store(true)
		}
		http.ServeContent(w, r, "log.txt", time.Time{}, bytes.NewReader(log.Bytes()))
	}))
	t.Cleanup(store.Close)
	gh := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/app/actions/jobs/7/logs":
			http.Redirect(w, r, store.URL+"/signed/log?sig=x", http.StatusFound)
		case "/repos/acme/app/actions/jobs/10/logs":
			http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
		case "/repos/acme/app/actions/jobs/8/logs":
			w.Write([]byte("first\nsecond\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(gh.Close)
	u, _ := url.Parse(store.URL)
	addr := netip.MustParseAddr(u.Hostname())
	pool := x509.NewCertPool()
	pool.AddCert(store.Certificate())
	old := jobLogStore
	jobLogStore = &integration.Client{Name: "github", Retries: -1,
		HTTP: &safehttp.Client{TLS: &tls.Config{RootCAs: pool}, AllowAddr: func(a netip.Addr) bool { return a == addr }}}
	t.Cleanup(func() { jobLogStore = old })

	c := &Client{BaseURL: gh.URL, HTTP: gh.Client()}
	ctx := context.Background()
	end, err := c.JobLogEnd(ctx, "acme", "app", 7)
	if err != nil {
		t.Fatal(err)
	}
	if len(end) > JobLogEndBytes || len(end) < JobLogEndBytes/2 {
		t.Fatalf("read %d bytes, want about the last %d", len(end), JobLogEndBytes)
	}
	if !strings.HasPrefix(string(end), "2026-12-15T10:00:00.0000000Z line ") {
		t.Fatalf("the end doesn't start at a whole line: %q", string(end[:60]))
	}
	if !strings.HasSuffix(string(end), "##[error]Process completed with exit code 1.\n") {
		t.Fatalf("the end misses the log's last line: %q", string(end[len(end)-60:]))
	}
	if authSeen.Load() {
		t.Fatal("GitHub's token was sent to the log's store")
	}

	if got, err := c.JobLogEnd(ctx, "acme", "app", 8); err != nil || string(got) != "first\nsecond\n" {
		t.Fatalf("a log GitHub answers itself: %q, %v", got, err)
	}
	for _, id := range []int64{9, 10} { // no log; no access to logs
		if _, err := c.JobLogEnd(ctx, "acme", "app", id); !errors.Is(err, ErrNoJobLog) {
			t.Fatalf("job %d: %v, want ErrNoJobLog", id, err)
		}
	}
}

// #6640: the tail ends at the last error line (the failed step's end, not
// the clean-up after it), with times and colour codes taken off.
func TestLogTail(t *testing.T) {
	t.Parallel()
	end := "2026-12-15T10:00:00.1234567Z ok 1\n" +
		"2026-12-15T10:00:00.1234567Z \x1b[31m--- FAIL: TestX\x1b[0m\n" +
		"2026-12-15T10:00:01.1234567Z ##[error]Process completed with exit code 1.\n" +
		"2026-12-15T10:00:02.1234567Z Post job cleanup.\n"
	got := logTail([]byte(end), 2)
	want := []string{"--- FAIL: TestX", "##[error]Process completed with exit code 1."}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("tail %q, want %q", got, want)
	}
	if got := logTail([]byte("a\nb\nc\n"), 5); strings.Join(got, "|") != "a|b|c" {
		t.Fatalf("no error line: %q, want every line", got)
	}
	if got := logTail(nil, 5); len(got) != 0 {
		t.Fatalf("empty log: %q", got)
	}
}

package web

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// #1810: the server's file's outbound.allow is applied at start to every
// outside call: a client reaches an allowed private address and no other;
// nothing set keeps the default (public addresses only); a value that
// can't be used stops start. Not parallel: it sets the server's outbound
// rules, which every client without its own reads.
func TestNewAppliesTheServersOutboundRules(t *testing.T) {
	t.Cleanup(func() { safehttp.SetOutbound(safehttp.Outbound{}) })
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "reached") }))
	defer target.Close()
	roots := x509.NewCertPool()
	roots.AddCert(target.Certificate())
	c := &safehttp.Client{TLS: &tls.Config{RootCAs: roots}}
	call := func(u string) error {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, u, nil)
		resp, err := c.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if b, _ := io.ReadAll(resp.Body); string(b) != "reached" {
			t.Fatalf("%s answered %q", u, b)
		}
		return nil
	}
	_, port, _ := strings.Cut(strings.TrimPrefix(target.URL, "https://"), ":")

	// Nothing set: exactly today's behaviour.
	if _, err := New(&github.Client{}, config.Default(), log); err != nil {
		t.Fatal(err)
	}
	if !safehttp.ServerOutbound().Empty() {
		t.Fatal("outbound rules set with nothing in the file")
	}
	if err := call(target.URL); !errors.Is(err, safehttp.ErrBlocked) {
		t.Fatalf("loopback with no allow list: %v, want refused", err)
	}

	cfg := config.Default()
	cfg.Outbound.Allow = []string{"127.0.0.1"}
	app, err := New(&github.Client{}, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	if got := safehttp.ServerOutbound().AllowList(); !slices.Equal(got, []string{"127.0.0.1"}) || !slices.Equal(app.outbound.AllowList(), got) {
		t.Fatalf("applied %v (server keeps %v), want [127.0.0.1]", got, app.outbound.AllowList())
	}
	if err := call(target.URL); err != nil {
		t.Fatalf("allowed address: %v", err)
	}
	for _, u := range []string{"https://127.0.0.2:" + port + "/", "https://[::1]:" + port + "/", "https://10.0.0.1/"} {
		if err := call(u); !errors.Is(err, safehttp.ErrBlocked) {
			t.Errorf("%s: %v, want refused: only 127.0.0.1 is allowed", u, err)
		}
	}

	// A value that can't be used stops start, says what to write, and
	// leaves the rules in force as they were.
	bad := config.Default()
	bad.Outbound.Allow = []string{"0.0.0.0/0"}
	if _, err := New(&github.Client{}, bad, log); err == nil || !strings.Contains(err.Error(), "outbound.allow") || !strings.Contains(err.Error(), "list only the private ranges") {
		t.Fatalf("New with outbound.allow 0.0.0.0/0: %v, want a plain error", err)
	}
	bad = config.Default()
	bad.Outbound.Proxy = "socks5://user:hunter2@proxy.example:1080"
	if _, err := New(&github.Client{}, bad, log); err == nil || !strings.Contains(err.Error(), "outbound.proxy") || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("New with a bad proxy: %v, want a plain error without the password", err)
	}
	if got := safehttp.ServerOutbound().AllowList(); !slices.Equal(got, []string{"127.0.0.1"}) {
		t.Errorf("a refused start changed the rules in force: %v", got)
	}
}

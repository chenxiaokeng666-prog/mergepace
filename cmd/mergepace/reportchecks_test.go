package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// mergepace report-checks sends what report_checks sends: the pull
// request, its head, the agent and each check (2026-12-15: builders had no
// command for it).
func TestReportChecksSendsTheChecks(t *testing.T) {
	var got map[string]any
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		w.Write([]byte(`{"why":"Checks saved for abc123."}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("MERGEPACE_URL", srv.URL)
	t.Setenv("MERGEPACE_TOKEN", "t")
	t.Setenv("MERGEPACE_AGENT", "builder-1")
	out := capture(t)
	code, err := runReportChecks([]string{"--repo", "acme/app", "--pr", "7", "--head", "abc123",
		"--check", "go test=passed", "--check", "e2e=Skipped: no browser here"})
	if err != nil || code != 0 {
		t.Fatalf("code %d, err %v", code, err)
	}
	if path != "/api/v1/checks" || got["repo"] != "acme/app" || got["pr"] != float64(7) || got["head"] != "abc123" || got["agent"] != "builder-1" {
		t.Fatalf("sent %s %v", path, got)
	}
	checks, _ := got["checks"].([]any)
	if len(checks) != 2 {
		t.Fatalf("checks: %v", got["checks"])
	}
	second, _ := checks[1].(map[string]any)
	if second["name"] != "e2e" || second["result"] != "skipped" || second["summary"] != "no browser here" {
		t.Fatalf("second check: %v", second)
	}
	if !strings.Contains(out.String(), "Checks saved") {
		t.Fatalf("printed %q", out.String())
	}
}

// A check that isn't name=passed|failed|skipped, or no check at all, is
// refused before any call.
func TestReportChecksRefusesBadChecks(t *testing.T) {
	t.Setenv("MERGEPACE_URL", "http://127.0.0.1:1")
	t.Setenv("MERGEPACE_TOKEN", "t")
	t.Setenv("MERGEPACE_AGENT", "builder-1")
	for _, args := range [][]string{
		{"--repo", "acme/app", "--pr", "7", "--head", "abc"},
		{"--repo", "acme/app", "--head", "abc", "--check", "a=passed"},
	} {
		if code, err := runReportChecks(args); err == nil || code != 2 {
			t.Errorf("%v: code %d, err %v; want a usage error", args, code, err)
		}
	}
	var c checkFlags
	for _, bad := range []string{"no-result", "=passed", "x=green"} {
		if err := c.Set(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

package main

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/duework"
	"github.com/mergepace/mergepace/internal/github"
)

// Two server copies are built from buildServer on one database and one fake
// clock, and each serves a request: what main wires is what a test can build.
func TestBuildServerTwoCopiesOnOneDatabase(t *testing.T) {
	t.Parallel()
	url := emptyDatabase(t)
	clock := &fakeClock{t: time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)}
	host := &hostCounts{sample: &githubtest.Sample{Now: clock.Now, Repos: []string{"acme/app1"}, Tasks: restartTasks, Pulls: restartPulls}}
	ts := githubtest.NewServer(t, host)

	first := buildTestServer(t, ts, url, clock)
	second := buildTestServer(t, ts, url, clock)
	if first.Persister == nil || second.Persister == nil || first.Due == nil || second.Due == nil {
		t.Fatal("a copy built with a database must have its persister and due-work runner")
	}
	if first.Handler == nil || first.Router == nil || second.Router == first.Router {
		t.Fatal("each copy must have its own handler and router")
	}
	for i, p := range []*serverParts{first, second} {
		rec := httptest.NewRecorder()
		p.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		if rec.Code != http.StatusOK {
			t.Errorf("copy %d: GET /healthz answered %d, want 200", i+1, rec.Code)
		}
		// The tick is there but closed without its secret: 404, not a missing route.
		rec = httptest.NewRecorder()
		p.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/internal/tick", nil))
		if rec.Code == http.StatusMethodNotAllowed {
			t.Errorf("copy %d: POST /internal/tick isn't routed", i+1)
		}
	}
}

// #4547: during a rotation of MERGEPACE_TOKEN_KEY the pages get the
// re-seal's answer for server admins' Needs you item: at once without a
// database (nothing is kept, so nothing to move), from the re-seal with
// one (not finished before its first look); without
// MERGEPACE_TOKEN_KEY_OLD there is no item.
func TestBuildServerRotationLeft(t *testing.T) {
	t.Parallel()
	build := func(dbURL, old string) *serverParts {
		t.Helper()
		ts := githubtest.NewServer(t, http.NotFoundHandler())
		env := map[string]string{"MERGEPACE_TOKEN_KEY": rotNewKey, "MERGEPACE_TOKEN_KEY_OLD": old}
		ctx, cancel := context.WithCancel(context.Background())
		t.Cleanup(cancel)
		parts, err := buildServer(ctx, serverInputs{Cfg: config.Default(), DatabaseURL: dbURL,
			GH: &github.Client{BaseURL: ts.URL, HTTP: githubtest.HTTP(ts)}, Log: slog.New(slog.DiscardHandler),
			Getenv: func(k string) string { return env[k] }, Background: duework.Requests})
		if err != nil {
			t.Fatal(err)
		}
		if parts.Persister != nil {
			t.Cleanup(parts.Persister.close)
		}
		return parts
	}
	if p := build("", rotOldKey); p.App.RotationLeft == nil || p.App.RotationLeft() != "MERGEPACE_TOKEN_KEY_OLD" {
		t.Error("no database, rotating: no item")
	}
	if p := build("", ""); p.App.RotationLeft != nil {
		t.Error("no MERGEPACE_TOKEN_KEY_OLD, no database: an item")
	}
	url := emptyDatabase(t)
	if p := build(url, rotOldKey); p.App.RotationLeft == nil || p.App.RotationLeft() != "" {
		t.Error("with a database: not the re-seal's answer, or finished before any look")
	}
	if p := build(url, ""); p.App.RotationLeft != nil {
		t.Error("no MERGEPACE_TOKEN_KEY_OLD, with a database: an item")
	}
}

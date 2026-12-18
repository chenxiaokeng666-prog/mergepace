package github

import (
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestLastChange(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/app/commits" || r.URL.Query().Get("per_page") != "1" {
			http.NotFound(w, r)
			return
		}
		switch r.URL.Query().Get("path") {
		case "CHANGELOG.md":
			io.WriteString(w, `[{"commit":{"committer":{"date":"2026-11-01T10:00:00Z"}}}]`)
		default:
			io.WriteString(w, `[]`)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	at, found, err := c.LastChange(context.Background(), "acme", "app", "CHANGELOG.md")
	if err != nil || !found || !at.Equal(time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC)) {
		t.Fatalf("got %v %v %v", at, found, err)
	}
	if _, found, err := c.LastChange(context.Background(), "acme", "app", "NEWS.md"); err != nil || found {
		t.Fatalf("no commit: found %v, err %v", found, err)
	}
}

func TestMergedSince(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/app/pulls" || r.URL.Query().Get("state") != "closed" {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, `[
			{"number":3,"updated_at":"2026-11-07T12:00:00Z","merged_at":"2026-11-07T11:00:00Z","body":"Fixes mergepace:docs-2. Part of #11"},
			{"number":4,"updated_at":"2026-11-07T11:30:00Z","merged_at":null,"body":"closed unmerged"},
			{"number":2,"updated_at":"2026-11-07T10:30:00Z","merged_at":"2026-11-07T10:00:00Z","body":"Fixes #9"},
			{"number":1,"updated_at":"2026-11-07T10:20:00Z","merged_at":"2026-11-05T10:00:00Z","body":""},
			{"number":0,"updated_at":"2026-11-01T00:00:00Z","merged_at":"2026-11-01T00:00:00Z","body":""}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.MergedSince(context.Background(), "acme", "app", time.Date(2026, 11, 7, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 2 || got[1].Number != 3 {
		t.Fatalf("got %+v, want #2 then #3", got)
	}
	if len(got[0].Closes) != 1 || got[0].Closes[0] != 9 || len(got[1].Fixes) != 1 || got[1].Fixes[0] != "mergepace:docs-2" {
		t.Fatalf("closes %v, fixes %v", got[0].Closes, got[1].Fixes)
	}
	if len(got[1].PartOf) != 1 || got[1].PartOf[0] != 11 || len(got[0].PartOf) != 0 {
		t.Fatalf("part of %v and %v, want none then #11", got[0].PartOf, got[1].PartOf)
	}
}

package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestOpenPullFrom(t *testing.T) {
	t.Parallel()
	var query string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.URL.RawQuery
		if r.URL.Query().Get("head") == "a:mergepace/none" {
			io.WriteString(w, `[]`)
			return
		}
		// A fork's branch of the same name never counts.
		io.WriteString(w, `[
			{"number":4,"html_url":"https://github.com/x/b/pull/4","head":{"ref":"mergepace/usage-report","repo":{"full_name":"x/b"}}},
			{"number":7,"html_url":"https://github.com/a/b/pull/7","head":{"ref":"mergepace/usage-report","repo":{"full_name":"a/b"}}}
		]`)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	p, found, err := cl.OpenPullFrom(context.Background(), "a", "b", "mergepace/usage-report")
	if err != nil || !found || p.Number != 7 || p.URL != "https://github.com/a/b/pull/7" {
		t.Fatalf("got %+v %v %v", p, found, err)
	}
	if want := "state=open&head=a%3Amergepace%2Fusage-report&sort=created&direction=desc&per_page=10"; query != want {
		t.Fatalf("query %q, want %q", query, want)
	}
	if _, found, err := cl.OpenPullFrom(context.Background(), "a", "b", "mergepace/none"); err != nil || found {
		t.Fatalf("none: %v %v", found, err)
	}
}

func TestLastMergedFrom(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("state") != "closed" {
			t.Errorf("state %q", r.URL.Query().Get("state"))
		}
		io.WriteString(w, `[
			{"number":9,"merged_at":null,"head":{"ref":"mergepace/usage-report","repo":{"full_name":"a/b"}}},
			{"number":8,"merged_at":"2026-11-20T10:00:00Z","head":{"ref":"mergepace/usage-report","repo":{"full_name":"a/b"}}},
			{"number":5,"merged_at":"2026-11-01T10:00:00Z","head":{"ref":"mergepace/usage-report","repo":{"full_name":"a/b"}}},
			{"number":3,"merged_at":"2026-11-21T10:00:00Z","head":{"ref":"mergepace/usage-report","repo":null}}
		]`)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	at, found, err := cl.LastMergedFrom(context.Background(), "a", "b", "mergepace/usage-report")
	if err != nil || !found || at.Format("2006-01-02") != "2026-11-20" {
		t.Fatalf("got %v %v %v", at, found, err)
	}
}

func TestCreatePull(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		status  int
		resp    string
		wantErr int
	}{
		"opened":       {201, `{"number":12,"html_url":"https://github.com/a/b/pull/12"}`, 0},
		"no access":    {403, `{"message":"Resource not accessible by integration"}`, 403},
		"already open": {422, `{"message":"Validation Failed","errors":[{"message":"A pull request already exists for a:mergepace/x."}]}`, 422},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var in map[string]any
			var path string
			srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.Method + " " + r.URL.Path
				json.NewDecoder(r.Body).Decode(&in)
				w.WriteHeader(c.status)
				io.WriteString(w, c.resp)
			}))
			defer srv.Close()
			cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
			p, err := cl.CreatePull(context.Background(), "a", "b", "mergepace/x", "main", "Add it", "Why")
			if path != "POST /repos/a/b/pulls" || in["head"] != "mergepace/x" || in["base"] != "main" || in["title"] != "Add it" || in["body"] != "Why" {
				t.Fatalf("sent %s %v", path, in)
			}
			var ge *Error
			switch {
			case c.wantErr == 0 && (err != nil || p.Number != 12 || p.URL != "https://github.com/a/b/pull/12"):
				t.Fatalf("got %+v %v", p, err)
			case c.wantErr != 0 && (!errors.As(err, &ge) || ge.Status != c.wantErr):
				t.Fatalf("got %v, want *Error %d", err, c.wantErr)
			}
		})
	}
}

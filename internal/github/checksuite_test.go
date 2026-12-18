package github

import (
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestPendingSuitesListsOnlyUnfinishedOtherApps(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/commits/abc/check-suites" {
			t.Errorf("unexpected read %s", r.URL.Path)
		}
		w.Write([]byte(`{"check_suites":[
			{"id":1,"status":"completed","app":{"id":15368,"slug":"github-actions","name":"GitHub Actions"}},
			{"id":2,"status":"in_progress","app":{"id":9,"slug":"github-actions","name":"GitHub Actions"}},
			{"id":3,"status":"in_progress","app":{"id":7,"slug":"cf-pages","name":"Cloudflare Pages"}},
			{"id":4,"status":"completed","app":{"id":8,"slug":"other","name":"Other"}}]}`))
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.PendingSuites(context.Background(), "o", "r", "abc")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != 3 || got[0].Name() != "Cloudflare Pages" {
		t.Fatalf("got %+v, want only Cloudflare Pages' suite 3", got)
	}
}

func TestRerequestCheckSuite(t *testing.T) {
	t.Parallel()
	var posts atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/check-suites/3/rerequest":
			if r.Method != http.MethodPost {
				t.Errorf("method %s, want POST", r.Method)
			}
			posts.Add(1)
			w.WriteHeader(http.StatusCreated)
		case "/repos/o/r/check-suites/4/rerequest":
			w.WriteHeader(http.StatusForbidden)
			w.Write([]byte(`{"message":"Resource not accessible by integration"}`))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
		}
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	if err := c.RerequestCheckSuite(context.Background(), "o", "r", 3); err != nil || posts.Load() != 1 {
		t.Fatalf("err %v, posts %d: want one clean POST", err, posts.Load())
	}
	var ge *Error
	if err := c.RerequestCheckSuite(context.Background(), "o", "r", 4); !errors.As(err, &ge) || ge.Status != http.StatusForbidden {
		t.Fatalf("a refusal must be an *Error with status 403, got %v", err)
	}
	if err := c.RerequestCheckSuite(context.Background(), "o", "r", 0); err == nil {
		t.Fatal("suite 0 must be refused without a request")
	}
}

package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/github"
)

// lookupRepoID: a repository the code host doesn't have gives "" and no
// error (marked gone once); any other failure is an error (tried again
// later, never marked gone).
func TestLookupRepoID(t *testing.T) {
	ids := &github.RepoIDs{Fetch: func(_ context.Context, owner, name string) (string, error) {
		switch name {
		case "app":
			return "42", nil
		case "gone":
			return "", github.ErrNoRepo
		}
		return "", errors.New("unreachable")
	}}
	look := lookupRepoID(ids)
	ctx := context.Background()
	if id, err := look(ctx, "acme/app"); id != "42" || err != nil {
		t.Fatalf("acme/app: %q, %v", id, err)
	}
	if id, err := look(ctx, "acme/gone"); id != "" || err != nil {
		t.Fatalf("acme/gone: %q, %v; want \"\" and no error", id, err)
	}
	if id, err := look(ctx, "acme/down"); id != "" || err == nil {
		t.Fatalf("acme/down: %q, %v; want an error", id, err)
	}
}

// Without a code host, fillIDs returns at once and fills in nothing.
func TestFillIDsWithoutCodeHost(t *testing.T) {
	done := make(chan struct{})
	go func() {
		(&persister{}).fillIDs(context.Background())
		close(done)
	}()
	<-done
}

// With the GitHub App, a deleted repository (or one the app was removed
// from) fails in the client's RepoToken with ghapp.ErrNotInstalled, before
// any request: through the real client, fetchRepoID and RepoIDs, the lookup marks it
// gone instead of failing, so the fill doesn't stop at that name.
func TestLookupRepoIDAppNotInstalled(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/app" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":42,"full_name":"acme/app"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	gh := &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), RepoToken: func(_ context.Context, owner, name string) (string, error) {
		if name == "gone" {
			return "", ghapp.ErrNotInstalled
		}
		if name == "down" {
			return "", errors.New("installation token: unreachable")
		}
		return "tok", nil
	}}
	look := lookupRepoID(&github.RepoIDs{Fetch: fetchRepoID(gh)})
	ctx := context.Background()
	if id, err := look(ctx, "acme/app"); id != "42" || err != nil {
		t.Fatalf("acme/app: %q, %v", id, err)
	}
	if id, err := look(ctx, "acme/gone"); id != "" || err != nil {
		t.Fatalf("acme/gone: %q, %v; want \"\" and no error (marked gone)", id, err)
	}
	if id, err := look(ctx, "acme/down"); id != "" || err == nil {
		t.Fatalf("acme/down: %q, %v; want an error (tried again later)", id, err)
	}
}

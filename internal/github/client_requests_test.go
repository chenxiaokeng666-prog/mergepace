package github

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/integration"
)

func TestErrorIncludesStatus(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	_, err := c.GetRepo(context.Background(), "o", "missing")
	ge, ok := err.(*Error)
	if !ok || ge.Status != 404 {
		t.Fatalf("got %v, want a 404 *Error", err)
	}
}

// Every call builds its request in newRequest: GitHub's headers, the JSON
// type only with a body, and the path's token. A request that can't be
// made is a *RequestError and, like one without a token, isn't counted.
func TestNewRequestOneHelper(t *testing.T) {
	c := &Client{BaseURL: "https://api.example", Log: quiet,
		RepoToken: func(context.Context, string, string) (string, error) { return "ghs_t", nil }}
	ctx := context.Background()
	get, err := c.newRequest(ctx, http.MethodGet, "/repos/acme/app", nil)
	if err != nil {
		t.Fatal(err)
	}
	post, err := c.newRequest(ctx, http.MethodPost, "/repos/acme/app/actions/workflows/a.yml/dispatches", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []*http.Request{get, post} {
		if r.Header.Get("Accept") != "application/vnd.github+json" || r.Header.Get("X-GitHub-Api-Version") != "2022-11-28" ||
			r.Header.Get("User-Agent") != "mergepace" || r.Header.Get("Authorization") != "Bearer ghs_t" {
			t.Errorf("%s headers: %v", r.Method, r.Header)
		}
	}
	if get.Header.Get("Content-Type") != "" || post.Header.Get("Content-Type") != "application/json" {
		t.Errorf("content types: GET %q, POST %q", get.Header.Get("Content-Type"), post.Header.Get("Content-Type"))
	}

	bad := &Client{BaseURL: "https://api.example/\x7f", Log: quiet,
		RepoToken: func(context.Context, string, string) (string, error) { return "ghs_t", nil }}
	sent := 0
	bad.HTTP = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		sent++
		return nil, errors.New("sent")
	})}
	cctx := integration.WithCaller(ctx, "sweep")
	_, err = bad.GetRepo(cctx, "acme", "app")
	var re *RequestError
	if !errors.As(err, &re) {
		t.Fatalf("got %v, want a *RequestError", err)
	}
	if sent != 0 {
		t.Fatalf("%d requests sent, want none", sent)
	}
	for _, u := range bad.Usage() {
		if u.Calls["sweep"] != 0 {
			t.Fatalf("calls counted: %v, want none (the request was never made)", u.Calls)
		}
	}
}

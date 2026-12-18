package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestCreateLabel(t *testing.T) {
	for name, c := range map[string]struct {
		status  int
		resp    string
		wantErr int // 0: no error, else the *Error status
	}{
		"created":        {201, `{"name":"agent-ready"}`, 0},
		"already exists": {422, `{"message":"Validation Failed","errors":[{"resource":"Label","code":"already_exists","field":"name"}]}`, 0},
		"no permission":  {403, `{"message":"Resource not accessible by integration"}`, 403},
		"not found":      {404, `{"message":"Not Found"}`, 404},
		"other 422":      {422, `{"message":"Validation Failed","errors":[{"resource":"Label","code":"invalid","field":"color"}]}`, 422},
	} {
		var method, path, got string
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path = r.Method, r.URL.Path
			b, _ := io.ReadAll(r.Body)
			got = string(b)
			w.WriteHeader(c.status)
			io.WriteString(w, c.resp)
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		err := cl.CreateLabel(context.Background(), "a", "b", "agent-ready", "#0e8a16", "A task for agents")
		srv.Close()
		if method != http.MethodPost || path != "/repos/a/b/labels" {
			t.Fatalf("%s: %s %s", name, method, path)
		}
		if want := `{"color":"0e8a16","description":"A task for agents","name":"agent-ready"}`; got != want {
			t.Fatalf("%s: body %s, want %s", name, got, want)
		}
		var ge *Error
		switch {
		case c.wantErr == 0 && err != nil:
			t.Fatalf("%s: %v", name, err)
		case c.wantErr != 0 && (!errors.As(err, &ge) || ge.Status != c.wantErr):
			t.Fatalf("%s: got %v, want *Error %d", name, err, c.wantErr)
		}
	}
}

func TestListLabelsPages(t *testing.T) {
	var pages []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages = append(pages, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Query().Get("page") == "1" {
			io.WriteString(w, "["+strings.Repeat(`{"name":"x"},`, 99)+`{"name":"last"}]`)
			return
		}
		io.WriteString(w, `[{"name":"more"}]`)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := cl.ListLabels(context.Background(), "a", "b")
	if err != nil || len(got) != 101 || got[99] != "last" || got[100] != "more" {
		t.Fatalf("got %d labels, %v", len(got), err)
	}
	if len(pages) != 2 || pages[0] != "/repos/a/b/labels?per_page=100&page=1" {
		t.Fatalf("requests = %v", pages)
	}
}

func TestListLabelsRefused(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	if _, err := cl.ListLabels(context.Background(), "a", "b"); err == nil {
		t.Fatal("want an error")
	}
}

func TestGetLabel(t *testing.T) {
	for name, c := range map[string]struct {
		status    int
		resp      string
		wantDesc  string
		wantFound bool
		wantErr   bool
	}{
		"found":   {200, `{"name":"agent ready","description":"Made by us"}`, "Made by us", true, false},
		"missing": {404, `{"message":"Not Found"}`, "", false, false},
		"broken":  {502, `{"message":"Server Error"}`, "", false, true},
	} {
		var path string
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path = r.URL.EscapedPath()
			w.WriteHeader(c.status)
			io.WriteString(w, c.resp)
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		desc, found, err := cl.GetLabel(context.Background(), "a", "b", "agent ready")
		srv.Close()
		if path != "/repos/a/b/labels/agent%20ready" {
			t.Fatalf("%s: path %s", name, path)
		}
		if desc != c.wantDesc || found != c.wantFound || (err != nil) != c.wantErr {
			t.Fatalf("%s: got %q %v %v", name, desc, found, err)
		}
	}
}

func TestLabelInUse(t *testing.T) {
	for name, c := range map[string]struct {
		resp string
		want bool
	}{
		"carried":     {`[{"number":3}]`, true},
		"not carried": {`[]`, false},
	} {
		var query url.Values
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/repos/a/b/issues" {
				t.Errorf("path %s", r.URL.Path)
			}
			query = r.URL.Query()
			io.WriteString(w, c.resp)
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		got, err := cl.LabelInUse(context.Background(), "a", "b", "agent-ready")
		srv.Close()
		if err != nil || got != c.want {
			t.Fatalf("%s: got %v, %v", name, got, err)
		}
		if query.Get("labels") != "agent-ready" || query.Get("state") != "open" || query.Get("per_page") != "1" {
			t.Fatalf("%s: query %v", name, query)
		}
	}
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(502) }))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	if _, err := cl.LabelInUse(context.Background(), "a", "b", "agent-ready"); err == nil {
		t.Fatal("an unread answer counted as not in use")
	}
}

func TestDeleteLabel(t *testing.T) {
	for name, c := range map[string]struct {
		status  int
		wantErr int // 0: no error, else the *Error status
	}{
		"deleted":       {204, 0},
		"already gone":  {404, 0},
		"no permission": {403, 403},
	} {
		var method, path string
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path = r.Method, r.URL.Path
			w.WriteHeader(c.status)
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		err := cl.DeleteLabel(context.Background(), "a", "b", "agent-ready")
		srv.Close()
		if method != http.MethodDelete || path != "/repos/a/b/labels/agent-ready" {
			t.Fatalf("%s: %s %s", name, method, path)
		}
		var ge *Error
		switch {
		case c.wantErr == 0 && err != nil:
			t.Fatalf("%s: %v", name, err)
		case c.wantErr != 0 && (!errors.As(err, &ge) || ge.Status != c.wantErr):
			t.Fatalf("%s: got %v, want *Error %d", name, err, c.wantErr)
		}
	}
}

func TestLabelDecodesDescription(t *testing.T) {
	t.Parallel()

	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[{"name":"a","description":"Made by us"},{"name":"b"}]`)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	var got []Label
	if err := cl.get(context.Background(), "/repos/a/b/labels", &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Description != "Made by us" || got[1].Description != "" {
		t.Fatalf("got %+v", got)
	}
}

func TestAddIssueLabel(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]int{"added": 200, "no permission": 403, "not found": 404} {
		var method, path, got string
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			method, path = r.Method, r.URL.Path
			b, _ := io.ReadAll(r.Body)
			got = string(b)
			w.WriteHeader(status)
			io.WriteString(w, `[]`)
		}))
		cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		err := cl.AddIssueLabel(context.Background(), "a", "b", 7, "jules")
		srv.Close()
		if method != http.MethodPost || path != "/repos/a/b/issues/7/labels" || got != `{"labels":["jules"]}` {
			t.Fatalf("%s: %s %s %s", name, method, path, got)
		}
		var ge *Error
		switch {
		case status == 200 && err != nil:
			t.Fatalf("%s: %v", name, err)
		case status != 200 && (!errors.As(err, &ge) || ge.Status != status):
			t.Fatalf("%s: got %v, want *Error %d", name, err, status)
		}
	}
}

package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestBranchRef(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/repos/a/b/git/ref/heads/mergepace/usage-report":
			io.WriteString(w, `{"ref":"refs/heads/mergepace/usage-report","object":{"sha":"abc"}}`)
		case "/repos/a/b/git/ref/heads/mergepace/other":
			// A name that only starts another branch's answers with a list.
			io.WriteString(w, `[{"ref":"refs/heads/mergepace/other-2","object":{"sha":"def"}}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, `{"message":"Not Found"}`)
		}
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	if sha, found, err := cl.BranchRef(ctx, "a", "b", "mergepace/usage-report"); err != nil || !found || sha != "abc" {
		t.Fatalf("existing: %q %v %v", sha, found, err)
	}
	if _, found, err := cl.BranchRef(ctx, "a", "b", "mergepace/missing"); err != nil || found {
		t.Fatalf("missing: %v %v", found, err)
	}
	if _, found, _ := cl.BranchRef(ctx, "a", "b", "mergepace/other"); found {
		t.Fatal("a list of other branches counted as the branch")
	}
}

func TestCreateAndResetBranch(t *testing.T) {
	t.Parallel()
	var calls []string
	var bodies []map[string]any
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.EscapedPath())
		var in map[string]any
		json.NewDecoder(r.Body).Decode(&in)
		bodies = append(bodies, in)
		io.WriteString(w, `{}`)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	if err := cl.CreateBranch(ctx, "a", "b", "mergepace/usage-report", "abc"); err != nil {
		t.Fatal(err)
	}
	if err := cl.ResetBranch(ctx, "a", "b", "mergepace/usage-report", "def"); err != nil {
		t.Fatal(err)
	}
	want := []string{"POST /repos/a/b/git/refs", "PATCH /repos/a/b/git/refs/heads/mergepace/usage-report"}
	if len(calls) != 2 || calls[0] != want[0] || calls[1] != want[1] {
		t.Fatalf("calls %v, want %v", calls, want)
	}
	if bodies[0]["ref"] != "refs/heads/mergepace/usage-report" || bodies[0]["sha"] != "abc" {
		t.Fatalf("create body %v", bodies[0])
	}
	if bodies[1]["sha"] != "def" || bodies[1]["force"] != true {
		t.Fatalf("reset body %v", bodies[1])
	}
}

func TestFileAtAndPutFile(t *testing.T) {
	t.Parallel()
	var put map[string]string
	var putPath string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/repos/a/b/contents/.claude/settings.json":
			if r.URL.Query().Get("ref") != "mergepace/usage-report" {
				t.Errorf("ref %q", r.URL.Query().Get("ref"))
			}
			io.WriteString(w, `{"type":"file","encoding":"base64","size":2,"sha":"blob1","content":"`+base64.StdEncoding.EncodeToString([]byte("{}"))+`"}`)
		case r.Method == http.MethodGet && r.URL.Path == "/repos/a/b/contents/.claude/dir":
			io.WriteString(w, `[]`)
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPut:
			putPath = r.URL.Path
			json.NewDecoder(r.Body).Decode(&put)
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	body, sha, found, err := cl.FileAt(ctx, "a", "b", "mergepace/usage-report", ".claude/settings.json")
	if err != nil || !found || sha != "blob1" || string(body) != "{}" {
		t.Fatalf("FileAt: %q %q %v %v", body, sha, found, err)
	}
	if _, _, found, err := cl.FileAt(ctx, "a", "b", "main", ".claude/none.json"); err != nil || found {
		t.Fatalf("missing: %v %v", found, err)
	}
	if _, _, _, err := cl.FileAt(ctx, "a", "b", "main", ".claude/dir"); err == nil {
		t.Fatal("a directory read as a file")
	}
	if err := cl.PutFile(ctx, "a", "b", "mergepace/usage-report", ".claude/settings.json", "Add it", []byte("{\"x\":1}"), "blob1"); err != nil {
		t.Fatal(err)
	}
	got, _ := base64.StdEncoding.DecodeString(put["content"])
	if putPath != "/repos/a/b/contents/.claude/settings.json" || put["branch"] != "mergepace/usage-report" || put["sha"] != "blob1" || put["message"] != "Add it" || string(got) != `{"x":1}` {
		t.Fatalf("PutFile sent %s %v", putPath, put)
	}
	if err := cl.PutFile(ctx, "a", "b", "", "x", "m", nil, ""); err == nil {
		t.Fatal("PutFile without a branch must refuse (never the default branch by omission)")
	}
}

func TestPutFileRefused(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"message":"Resource not accessible by integration"}`)
	}))
	defer srv.Close()
	cl := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	err := cl.PutFile(context.Background(), "a", "b", "mergepace/x", "f", "m", []byte("x"), "")
	var ge *Error
	if !errors.As(err, &ge) || ge.Status != http.StatusForbidden {
		t.Fatalf("got %v, want *Error 403", err)
	}
}

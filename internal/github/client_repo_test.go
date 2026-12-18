package github

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// GetRepo reads the owner's login and account ID from the repository's
// answer (#2036), and leaves them zero when the answer has no owner.
func TestGetRepoReadsTheOwner(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/o/bare" {
			io.WriteString(w, `{"id":6,"full_name":"o/bare"}`)
			return
		}
		io.WriteString(w, `{"id":5,"full_name":"o/r","default_branch":"main","owner":{"login":"o","id":42,"type":"User"}}`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.GetRepo(context.Background(), "o", "r")
	if err != nil {
		t.Fatal(err)
	}
	if got.Owner != (RepoOwner{Login: "o", ID: 42, Type: "User"}) || got.ID != 5 || got.DefaultBranch != "main" {
		t.Errorf("got %+v", got)
	}
	if got.Owner.Kind() != OwnerAccount {
		t.Errorf("kind of a User owner = %q, want %q", got.Owner.Kind(), OwnerAccount)
	}
	bare, err := c.GetRepo(context.Background(), "o", "bare")
	if err != nil {
		t.Fatal(err)
	}
	if bare.Owner != (RepoOwner{}) || bare.Owner.Kind() != "" {
		t.Errorf("owner without one in the answer: %+v", bare.Owner)
	}
}

// An owner's kind is read from its type; a type Mergepace doesn't know is
// no kind, never a guess.
func TestRepoOwnerKind(t *testing.T) {
	t.Parallel()
	for typ, want := range map[string]string{"Organization": OwnerOrganization, "User": OwnerAccount, "Bot": "", "organization": "", "": ""} {
		if got := (RepoOwner{Type: typ}).Kind(); got != want {
			t.Errorf("Kind of type %q = %q, want %q", typ, got, want)
		}
	}
}

func TestRepoTokenMatchesThePath(t *testing.T) {
	var asked []string
	c := &Client{Token: "personal", RepoToken: func(_ context.Context, owner, name string) (string, error) {
		asked = append(asked, owner+"/"+name)
		return "inst-" + owner + "/" + name, nil
	}}
	ctx := context.Background()
	for path, want := range map[string]string{
		"/repos/acme/app/pulls?state=open": "inst-acme/app",
		"/repos/acme/app":                  "inst-acme/app",
		"/repos/a%2Fb/app/pulls":           "inst-a/b/app",
		"/user":                            "personal",
	} {
		got, err := c.tokenFor(ctx, path)
		if err != nil || got != want {
			t.Errorf("tokenFor(%q) = %q %v, want %q", path, got, err, want)
		}
	}
	for _, path := range []string{"/repos/", "/repos/acme", "/repos//app", "/repos/%zz/app"} {
		if got, err := c.tokenFor(ctx, path); err == nil {
			t.Errorf("tokenFor(%q) = %q, want an error, never the personal token", path, got)
		}
	}
}

func TestTreePaths(t *testing.T) {
	for _, truncated := range []bool{false, true} {
		var asked string
		srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			asked = r.URL.Path + "?" + r.URL.RawQuery
			fmt.Fprintf(w, `{"sha":"t1","tree":[{"path":"docs","type":"tree"},{"path":"docs/a.md","type":"blob"},{"path":"vendor/lib","type":"commit"},{"path":"","type":"blob"}],"truncated":%t}`, truncated)
		}))
		c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
		paths, complete, err := c.TreePaths(context.Background(), "o", "r", "abc123")
		srv.Close()
		if err != nil {
			t.Fatal(err)
		}
		if asked != "/repos/o/r/git/trees/abc123?recursive=1" {
			t.Fatalf("asked %s", asked)
		}
		if want := []string{"docs", "docs/a.md", "vendor/lib"}; !reflect.DeepEqual(paths, want) {
			t.Fatalf("paths = %v, want %v", paths, want)
		}
		if complete == truncated {
			t.Fatalf("truncated %t: complete = %t", truncated, complete)
		}
	}
}

func TestTreePathsError(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "gone", http.StatusConflict) // an empty repository
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	if _, _, err := c.TreePaths(context.Background(), "o", "r", "abc"); err == nil {
		t.Fatal("no error")
	}
}

// ValidRepo refuses dot segments and anything outside a name's characters,
// in either part, so a name can't step out of the /repos/ path.
func TestValidRepo(t *testing.T) {
	t.Parallel()
	cases := []struct {
		owner, name string
		want        bool
	}{
		{"octo", "app", true},
		{"octo_acme", "my.app-2", true},
		{"octo", ".github", true},
		{".", "app", false},
		{"..", "app", false},
		{"octo", ".", false},
		{"octo", "..", false},
		{"", "app", false},
		{"octo", "", false},
		{"octo/x", "app", false},
		{"octo", "a b", false},
		{"octo", strings.Repeat("a", 101), false},
	}
	for _, c := range cases {
		if got := ValidRepo(c.owner, c.name); got != c.want {
			t.Errorf("ValidRepo(%q, %q) = %v, want %v", c.owner, c.name, got, c.want)
		}
	}
}

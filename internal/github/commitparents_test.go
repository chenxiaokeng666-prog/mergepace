package github

import (
	"context"
	"io"
	"net/http"
	"slices"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestCommitParents(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/app/git/commits/merge1":
			io.WriteString(w, `{"sha":"merge1","parents":[{"sha":"head0"},{"sha":"main9"}]}`)
		case "/repos/acme/app/git/commits/root":
			io.WriteString(w, `{"sha":"root","parents":[]}`)
		case "/repos/acme/app/git/commits/blank":
			io.WriteString(w, `{"sha":"blank","parents":[{"sha":""}]}`)
		case "/repos/acme/app/git/commits/nosha":
			io.WriteString(w, `{"parents":[{"sha":"x"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	got, err := c.CommitParents(ctx, "acme", "app", "merge1")
	if err != nil || !slices.Equal(got, []string{"head0", "main9"}) {
		t.Fatalf("parents %v, %v; want the first parent first", got, err)
	}
	if got, err := c.CommitParents(ctx, "acme", "app", "root"); err != nil || len(got) != 0 {
		t.Fatalf("a root commit: %v, %v", got, err)
	}
	for _, sha := range []string{"blank", "nosha", "gone"} {
		if _, err := c.CommitParents(ctx, "acme", "app", sha); err == nil {
			t.Errorf("%s: an answer that can't be read must be an error", sha)
		}
	}
}

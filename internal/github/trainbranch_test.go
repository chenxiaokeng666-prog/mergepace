package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func TestTrainBranchCalls(t *testing.T) {
	t.Parallel()
	var deleted []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/repos/acme/app/merges":
			b, _ := io.ReadAll(r.Body)
			switch {
			case strings.Contains(string(b), `"head":"good"`) && strings.Contains(string(b), `"base":"mergepace/train/3"`):
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, `{"sha":"merged1"}`)
			case strings.Contains(string(b), `"head":"already"`):
				w.WriteHeader(http.StatusNoContent)
			case strings.Contains(string(b), `"head":"clash"`):
				w.WriteHeader(http.StatusConflict)
				io.WriteString(w, `{"message":"Merge conflict"}`)
			case strings.Contains(string(b), `"head":"blank"`):
				w.WriteHeader(http.StatusCreated)
				io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusNotFound)
				io.WriteString(w, `{"message":"Not Found"}`)
			}
		case r.URL.Path == "/repos/acme/app/git/ref/heads/mergepace/train/3":
			io.WriteString(w, `{"ref":"refs/heads/mergepace/train/3","object":{"sha":"branchhead"}}`)
		case r.URL.Path == "/repos/acme/app/git/commits/c1":
			io.WriteString(w, `{"sha":"c1","tree":{"sha":"t1"}}`)
		case r.URL.Path == "/repos/acme/app/git/commits/notree":
			io.WriteString(w, `{"sha":"notree"}`)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/repos/acme/app/git/refs/heads/"):
			b := strings.TrimPrefix(r.URL.Path, "/repos/acme/app/git/refs/heads/")
			deleted = append(deleted, b)
			switch b {
			case "gone":
				w.WriteHeader(http.StatusUnprocessableEntity)
				io.WriteString(w, `{"message":"Reference does not exist"}`)
			case "locked":
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, `{"message":"Forbidden"}`)
			default:
				w.WriteHeader(http.StatusNoContent)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()

	if sha, err := c.MergeIntoBranch(ctx, "acme", "app", "mergepace/train/3", "good", "m"); err != nil || sha != "merged1" {
		t.Errorf("merge = %q, %v; want merged1", sha, err)
	}
	if sha, err := c.MergeIntoBranch(ctx, "acme", "app", "mergepace/train/3", "already", ""); err != nil || sha != "branchhead" {
		t.Errorf("nothing to merge = %q, %v; want the branch's head", sha, err)
	}
	if _, err := c.MergeIntoBranch(ctx, "acme", "app", "mergepace/train/3", "clash", ""); !errors.Is(err, ErrMergeConflict) {
		t.Errorf("conflict = %v, want ErrMergeConflict", err)
	}
	if _, err := c.MergeIntoBranch(ctx, "acme", "app", "mergepace/train/3", "blank", ""); err == nil {
		t.Error("a merge without its commit must be an error")
	}
	if _, err := c.MergeIntoBranch(ctx, "acme", "app", "mergepace/train/3", "missing", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing head = %v, want not found", err)
	}

	if tree, err := c.CommitTree(ctx, "acme", "app", "c1"); err != nil || tree != "t1" {
		t.Errorf("tree = %q, %v", tree, err)
	}
	for _, sha := range []string{"notree", "nothere"} {
		if _, err := c.CommitTree(ctx, "acme", "app", sha); err == nil {
			t.Errorf("%s: an answer without a tree must be an error", sha)
		}
	}

	if err := c.DeleteBranch(ctx, "acme", "app", "mergepace/train/3"); err != nil {
		t.Errorf("delete: %v", err)
	}
	if err := c.DeleteBranch(ctx, "acme", "app", "gone"); err != nil {
		t.Errorf("a branch already gone: %v, want no error", err)
	}
	if err := c.DeleteBranch(ctx, "acme", "app", "locked"); err == nil {
		t.Error("a refused delete must be an error")
	}
	if deleted[0] != "mergepace/train/3" {
		t.Errorf("deleted %q, want the train branch with its slashes", deleted[0])
	}
}

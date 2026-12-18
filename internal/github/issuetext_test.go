package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// IssueText reads an issue's body as it is now, with its updated_at (zero
// when the answer has none); a pull request, an issue
// moved to another repository or one that isn't there is an error, never
// another text.
func TestIssueText(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/o/r/issues/1":
			fmt.Fprint(w, `{"number":1,"body":"Do it.\r\nPaths: a/**","updated_at":"2026-11-30T09:00:05Z","repository_url":"https://api.example/repos/o/r"}`)
		case "/repos/o/r/issues/2": // no text
			fmt.Fprint(w, `{"number":2,"body":null,"repository_url":"https://api.example/repos/O/R"}`)
		case "/repos/o/r/issues/3": // a pull request
			fmt.Fprint(w, `{"number":3,"body":"x","repository_url":"https://api.example/repos/o/r","pull_request":{"url":"x"}}`)
		case "/repos/o/r/issues/4":
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		case "/repos/o/r/issues/6": // moved: the redirect lands on another repository
			http.Redirect(w, r, "/repos/o/other/issues/17", http.StatusMovedPermanently)
		case "/repos/o/other/issues/17":
			fmt.Fprint(w, `{"number":17,"body":"elsewhere","repository_url":"https://api.example/repos/o/other"}`)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	if got, at, err := c.IssueText(ctx, "o", "r", 1); err != nil || got != "Do it.\r\nPaths: a/**" ||
		!at.Equal(time.Date(2026, 11, 30, 9, 0, 5, 0, time.UTC)) {
		t.Errorf("#1: %q at %v, %v", got, at, err)
	}
	if got, at, err := c.IssueText(ctx, "o", "r", 2); err != nil || got != "" || !at.IsZero() {
		t.Errorf("#2: %q at %v, %v", got, at, err)
	}
	if _, _, err := c.IssueText(ctx, "o", "r", 3); !errors.Is(err, ErrNotIssue) {
		t.Errorf("#3: %v, want ErrNotIssue", err)
	}
	if _, _, err := c.IssueText(ctx, "o", "r", 4); !errors.Is(err, ErrNotFound) {
		t.Errorf("#4: %v, want ErrNotFound", err)
	}
	if got, _, err := c.IssueText(ctx, "o", "r", 6); err == nil {
		t.Errorf("#6: %q, want an error for a moved issue", got)
	}
	if _, _, err := c.IssueText(ctx, "o", "r", 0); err == nil {
		t.Error("#0: no error")
	}
}

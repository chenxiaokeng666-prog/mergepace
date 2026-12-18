package github

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// #5269: an answer pressed on Today is posted and the label removed with
// the person's own token, never the installation's; a refusal of the
// comment sends nothing more; a label already gone is not an error; a
// refused label removal after the comment says the label is left; no
// token, a bad login or a repository the installation doesn't reach sends
// nothing; the token never shows in an error.
func TestAnswerAsPerson(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var seen []string // "METHOD path token"
	var comments []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+tok)
		mu.Unlock()
		switch {
		case tok == "ghu_ro":
			http.Error(w, `{"message":"Resource not accessible by integration"}`, http.StatusForbidden)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/comments"):
			mu.Lock()
			comments = append(comments, string(body))
			mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			io.WriteString(w, `{"id":1}`)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/issues/8/"):
			http.Error(w, `{"message":"Label does not exist"}`, http.StatusNotFound)
		case r.Method == http.MethodDelete && strings.Contains(r.URL.Path, "/issues/9/"):
			http.Error(w, `{"message":"Server Error"}`, http.StatusUnprocessableEntity)
		case r.Method == http.MethodDelete:
			io.WriteString(w, `[]`)
		default:
			http.NotFound(w, r)
		}
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv),
		RepoToken: func(_ context.Context, owner, name string) (string, error) {
			if name == "elsewhere" {
				return "", errors.New("not installed")
			}
			return "ghs_t", nil
		}}
	took := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := seen
		seen = nil
		return out
	}
	ctx := context.Background()

	if err := c.AnswerAsPerson(ctx, "acme", "app", 7, "Answer: keep it", "needs-answer", "octo", "ghu_p"); err != nil {
		t.Fatal(err)
	}
	if got := took(); !slices.Equal(got, []string{"POST /repos/acme/app/issues/7/comments ghu_p", "DELETE /repos/acme/app/issues/7/labels/needs-answer ghu_p"}) {
		t.Fatalf("calls: %q, want the comment and the label with the person's token", got)
	}
	if len(comments) != 1 || !strings.Contains(comments[0], `"Answer: keep it"`) {
		t.Fatalf("comment body: %q", comments)
	}
	// The label already gone: answered all the same.
	if err := c.AnswerAsPerson(ctx, "acme", "app", 8, "Answer: x", "needs-answer", "octo", "ghu_p"); err != nil {
		t.Fatalf("label gone: %v", err)
	}
	took()
	// The label refused after the comment: posted, label left.
	if err := c.AnswerAsPerson(ctx, "acme", "app", 9, "Answer: x", "needs-answer", "octo", "ghu_p"); !errors.Is(err, ErrLabelLeft) {
		t.Fatalf("label refused: %v, want ErrLabelLeft", err)
	}
	took()
	// Their sign-in may not write issues: refused, nothing more sent.
	err := c.AnswerAsPerson(ctx, "acme", "app", 7, "Answer: x", "needs-answer", "octo", "ghu_ro")
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusForbidden {
		t.Fatalf("refused: %v, want a 403 *Error", err)
	}
	if strings.Contains(err.Error(), "ghu_ro") {
		t.Fatal("the token shows in the error")
	}
	if got := took(); len(got) != 1 {
		t.Fatalf("calls after a refused comment: %q, want only the comment", got)
	}
	// Nothing sent: no token, a bad login, no label, or a repository the
	// installation doesn't reach.
	for _, tc := range []struct{ name, login, tok, label string }{
		{"app", "octo", "", "needs-answer"},
		{"app", "../x", "ghu_p", "needs-answer"},
		{"app", "octo", "ghu_p", " "},
		{"elsewhere", "octo", "ghu_p", "needs-answer"},
	} {
		if err := c.AnswerAsPerson(ctx, "acme", tc.name, 7, "Answer: x", tc.label, tc.login, tc.tok); !errors.Is(err, ErrNoPersonWrite) {
			t.Errorf("%+v: %v, want ErrNoPersonWrite", tc, err)
		}
	}
	if got := took(); len(got) != 0 {
		t.Fatalf("calls with no person or no installation: %q", got)
	}
}

package github

import (
	"context"
	"net/http"
	"strconv"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// SetIssueBody saves the text; a refusal, even one whose answer is cut
// short, is an error, never "saved".
func TestSetIssueBody(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPatch {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		switch r.URL.Path {
		case "/repos/o/r/issues/1":
			w.Write([]byte(`{"number":1}`))
		case "/repos/o/r/issues/2": // 422, its answer cut short
			w.Header().Set("Content-Length", strconv.Itoa(500))
			w.WriteHeader(http.StatusUnprocessableEntity)
			w.Write([]byte(`{"message":"Valid`))
		default:
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	ctx := context.Background()
	if err := c.SetIssueBody(ctx, "o", "r", 1, "x"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{2, 3} {
		if err := c.SetIssueBody(ctx, "o", "r", n, "x"); err == nil {
			t.Fatalf("%d: a refusal counted as saved", n)
		}
	}
}

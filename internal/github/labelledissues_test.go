package github

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// LabelledSince asks for every state since a time, and returns what comes.
func TestLabelledSinceAnyState(t *testing.T) {
	t.Parallel()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/repos/o/r/issues" || q.Get("labels") != "idea" || q.Get("state") != "all" ||
			q.Get("since") != "2026-11-18T08:00:00Z" || q.Get("sort") != "updated" || q.Get("page") != "1" {
			t.Errorf("read %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		fmt.Fprint(w, `[{"number":5,"title":"a","created_at":"2026-11-18T09:00:00Z"},{"number":4,"pull_request":{"url":"x"}}]`)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.LabelledSince(context.Background(), "o", "r", "idea", time.Date(2026, 11, 18, 8, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != 5 || got[1].PullRequest == nil {
		t.Fatalf("got %+v", got)
	}
}

// LabelledSince reads further pages and, past its limit, gives an error
// instead of a part of the list.
func TestLabelledSinceBounded(t *testing.T) {
	t.Parallel()
	var pages atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages.Add(1)
		list := make([]string, 100)
		for i := range list {
			list[i] = `{"number":1}`
		}
		fmt.Fprint(w, "["+strings.Join(list, ",")+"]")
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	got, err := c.LabelledSince(context.Background(), "o", "r", "idea", time.Time{})
	if !errors.Is(err, ErrTooManyLabelled) || got != nil {
		t.Fatalf("got %d issues, error %v; want ErrTooManyLabelled", len(got), err)
	}
	if pages.Load() != maxLabelledSincePages {
		t.Errorf("read %d pages, want %d", pages.Load(), maxLabelledSincePages)
	}
}

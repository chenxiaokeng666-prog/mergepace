package main

import (
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/setupcheck"
)

// The Setup source answers whether Mergepace's own check gets an event
// from the App's events as saved: Yes when it is among them, No when not,
// NotRead before any read or after a refused one; the settings link only
// when one is saved. Answering reads nothing from GitHub.
func TestSetupOwnCheckFromAppEvents(t *testing.T) {
	t.Parallel()
	key, err := restartKey()
	if err != nil {
		t.Fatal(err)
	}
	var reads, refuse atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reads.Add(1)
		if refuse.Load() != 0 {
			http.Error(w, `{"message":"Forbidden"}`, http.StatusForbidden)
			return
		}
		fmt.Fprint(w, `{"slug":"mp","owner":{"login":"acme","type":"Organization"},"events":["merge_group","push"]}`)
	}))
	t.Cleanup(srv.Close)
	a := ghapp.New(7, key, srv.URL)
	a.HTTP = githubtest.HTTP(srv)
	own := &ghapp.OwnEvents{App: a}
	s := setupWithQueue{own: own}
	ctx := context.Background()

	if got := s.OwnCheckEvent(ctx, "merge_group"); got != setupcheck.NotRead {
		t.Errorf("before a read: %v", got)
	}
	if _, ok := s.OwnCheckLink(ctx); ok {
		t.Error("a link before a read")
	}
	if reads.Load() != 0 {
		t.Fatal("answering read GitHub")
	}
	if err := own.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.OwnCheckEvent(ctx, "merge_group"); got != setupcheck.Yes {
		t.Errorf("subscribed: %v", got)
	}
	if got := s.OwnCheckEvent(ctx, "queue_event"); got != setupcheck.No {
		t.Errorf("not subscribed: %v", got)
	}
	if l, ok := s.OwnCheckLink(ctx); !ok || l.Text != "App settings on GitHub" || l.URL == "" {
		t.Errorf("link %+v %v", l, ok)
	}
	refuse.Store(1)
	if err := own.Refresh(ctx); err == nil {
		t.Fatal("a refused read gave no error")
	}
	if got := s.OwnCheckEvent(ctx, "merge_group"); got != setupcheck.NotRead {
		t.Errorf("after a refused read: %v", got)
	}
	// Without the App, nothing is known and nothing is read.
	none := setupWithQueue{}
	none.OwnCheckNeeded()
	none.OwnCheckChanged()
	if got := none.OwnCheckEvent(ctx, "merge_group"); got != setupcheck.NotRead {
		t.Errorf("without the App: %v", got)
	}
}

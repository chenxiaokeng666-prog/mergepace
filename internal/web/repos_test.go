package web

import (
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// requestAs is a request carrying the cookies of the signed-in browser c.
func requestAs(t *testing.T, srv *httptest.Server, c *http.Client) *http.Request {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	u := srv.URL
	req.Host = strings.TrimPrefix(u, "http://")
	jar := c.Jar
	if jar == nil {
		t.Skip("client keeps no cookies")
	}
	parsed, _ := http.NewRequest(http.MethodGet, u+"/", nil)
	for _, ck := range jar.Cookies(parsed.URL) {
		req.AddCookie(ck)
	}
	return req
}

func TestMyReposKeepsLastListPerPerson(t *testing.T) {
	t.Parallel()

	srv, app, _, c := signedInMergeSite(t)
	app.frameAfterFn = firedAfter
	r := requestAs(t, srv, c)
	app.setListRepos((&heldList{release: closedChan(), repos: []string{"acme/one"}}).list)
	if got := app.myRepos(r); !slices.Equal(got, []string{"acme/one"}) {
		t.Fatalf("first list: %v", got)
	}

	// The host holds: the last list answers, and only one refresh runs.
	held := &heldList{release: make(chan struct{}), repos: []string{"acme/two"}}
	app.setListRepos(held.list)
	for i := 0; i < 3; i++ {
		if got := app.myRepos(r); !slices.Equal(got, []string{"acme/one"}) {
			t.Fatalf("held list: %v", got)
		}
	}
	for held.calls.Load() == 0 {
		runtime.Gosched() // the refresh has started
	}
	if n := held.calls.Load(); n != 1 {
		t.Errorf("refreshes at once = %d, want 1", n)
	}
	close(held.release)
	for { // the refresh ends and keeps its list
		app.mu.Lock()
		busy := false
		for _, e := range app.repoLists {
			busy = busy || e.reading != nil
		}
		app.mu.Unlock()
		if !busy {
			break
		}
		runtime.Gosched()
	}

	// It expires after ten minutes: with the host held again it waits.
	app.mu.Lock()
	for _, e := range app.repoLists {
		e.at = app.Now().Add(-repoListTTL)
		e.reading = nil
	}
	app.mu.Unlock()
	done := make(chan []string)
	again := &heldList{release: make(chan struct{}), repos: []string{"acme/three"}}
	app.setListRepos(again.list)
	go func() { done <- app.myRepos(r) }()
	for again.calls.Load() == 0 {
		runtime.Gosched() // the read has started
	}
	select {
	case got := <-done:
		t.Fatalf("an expired list answered without waiting: %v", got)
	default: // the read is held, so the page is still waiting
	}
	close(again.release)
	if got := <-done; !slices.Equal(got, []string{"acme/three"}) {
		t.Fatalf("after waiting: %v", got)
	}

	// Another person never sees it, and signing out drops it.
	if key, ok := app.repoListKey(r); !ok || key == "" {
		t.Fatal("no key for a signed-in person")
	}
	app.forgetRepoList(r)
	app.mu.Lock()
	n := len(app.repoLists)
	app.mu.Unlock()
	if n != 0 {
		t.Errorf("lists kept after sign-out: %d", n)
	}
	if _, ok := app.repoListKey(httptest.NewRequest(http.MethodGet, "/", nil)); ok {
		t.Error("a request with no sign-in has a list")
	}
}

func TestRepoListsAreBounded(t *testing.T) {
	t.Parallel()

	_, app, _, _ := signedInMergeSite(t)
	now := app.Now()
	app.mu.Lock()
	defer app.mu.Unlock()
	app.repoLists = map[string]*repoListEntry{}
	for i := 0; i < repoListKept; i++ {
		app.repoLists["u"+strconv.Itoa(i)] = &repoListEntry{at: now.Add(time.Duration(i) * time.Second)}
	}
	if !app.keepRepoListLocked("new", &repoListEntry{at: now}) {
		t.Fatal("full: couldn't keep a new list")
	}
	if len(app.repoLists) != repoListKept {
		t.Errorf("kept %d, want %d", len(app.repoLists), repoListKept)
	}
	if _, ok := app.repoLists["u0"]; ok {
		t.Error("the oldest list wasn't dropped")
	}
	// All being read: nothing can go, so nothing new is kept.
	for _, e := range app.repoLists {
		e.reading = make(chan struct{})
	}
	if app.keepRepoListLocked("another", &repoListEntry{}) {
		t.Error("kept a list with every place in use")
	}
}

func closedChan() chan struct{} {
	c := make(chan struct{})
	close(c)
	return c
}

// #4130: the not-found page points one repository to its Today (#4128).
func TestNotFoundMessage(t *testing.T) {
	t.Parallel()
	one := notFoundMessage([]string{"acme/app"})
	if !strings.Contains(one, "your repository's Today") || strings.Contains(one, "All repositories") {
		t.Errorf("one repository: %q", one)
	}
	many := notFoundMessage([]string{"acme/app", "acme/web"})
	if !strings.Contains(many, "All repositories") {
		t.Errorf("several repositories: %q", many)
	}
}

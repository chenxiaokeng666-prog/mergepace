package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// A read of the App's owner that failed only because its caller went away
// (a closed tab) isn't kept for everyone else and leaves what was kept; a
// real failure, a timed-out read included, is kept for appOwnerFailTTL
// (#2290, #2300).
func TestAppOwnerCancelledReadNotKept(t *testing.T) {
	t.Parallel()
	var reads atomic.Int64
	var broken atomic.Bool
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			w.Write([]byte(`{"login":"octo","id":7}`))
		case "/apps/mergepace-app":
			reads.Add(1)
			if broken.Load() {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write([]byte(`{"owner":{"login":"acme","id":42,"type":"Organization"}}`))
		}
	}))
	defer gh.Close()
	s, _, clock := newUnknownTest(t)
	s.cfg.GitHubURL, s.cfg.APIURL, s.cfg.HTTP = gh.URL, gh.URL, gh.Client()
	sid := strings.Repeat("5", idLen)
	s.sessionID = func() string { return sid }
	state := strings.Repeat("a", idLen)
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
	w := httptest.NewRecorder()
	s.Callback(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sign-in answered %d: %s", w.Code, w.Body)
	}

	gone, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.AppOwner(gone, cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("a cancelled caller read the owner")
	}
	o, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app")
	if err != nil || o.Login != "acme" || o.ID != 42 || o.Person {
		t.Fatalf("after a cancelled read, the next caller got %+v, %v; want acme from GitHub", o, err)
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("%d reads from GitHub, want 1", n)
	}

	// A real failure is kept for a minute, then read again.
	clock.Add(int64(appOwnerTTL))
	broken.Store(true)
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("a failed read gave an owner")
	}
	before := reads.Load()
	clock.Add(int64(appOwnerFailTTL - time.Second))
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("the kept failure gave an owner")
	}
	if n := reads.Load(); n != before {
		t.Fatalf("a failure wasn't kept: %d more reads within the minute", n-before)
	}
	broken.Store(false)
	clock.Add(int64(time.Second))
	if o, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err != nil || o.Login != "acme" {
		t.Fatalf("after the minute: %+v, %v; want acme", o, err)
	}

	// Once that answer is old, a cancelled read leaves it kept as it was.
	s.mu.Lock()
	kept := s.appOwner
	s.mu.Unlock()
	clock.Add(int64(appOwnerTTL))
	if _, err := s.AppOwner(gone, cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("a cancelled caller read the owner")
	}
	s.mu.Lock()
	after, slug := s.appOwner, s.appOwnerSlug
	s.mu.Unlock()
	if slug != "mergepace-app" || after.err != nil || after.owner != kept.owner || !after.at.Equal(kept.at) {
		t.Fatalf("a cancelled read changed what was kept: %+v, want %+v", after, kept)
	}

	// A read that timed out (GitHub slower than the caller waits) is kept
	// for appOwnerFailTTL, so the next checks don't ask GitHub again (#2300).
	slow, cancelSlow := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancelSlow()
	if _, err := s.AppOwner(slow, cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("a timed-out read gave an owner")
	}
	before = reads.Load()
	clock.Add(int64(appOwnerFailTTL - time.Second))
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("a timed-out read wasn't kept: the next caller read the owner within the minute")
	}
	if n := reads.Load(); n != before {
		t.Fatalf("a timed-out read wasn't kept: %d more reads within the minute", n-before)
	}
	clock.Add(int64(time.Second))
	if o, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err != nil || o.Login != "acme" {
		t.Fatalf("after the minute: %+v, %v; want acme", o, err)
	}
}

// roundTripFunc is an http.RoundTripper made from a function.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// appOwnerTest signs octo in on a Sessions whose reads of
// /apps/{slug} go to apps; everything else goes to a fake GitHub.
func appOwnerTest(t *testing.T, apps roundTripFunc) (*Sessions, string, *atomic.Int64) {
	t.Helper()
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/login/oauth/access_token":
			w.Write([]byte(`{"access_token":"gho_secret","expires_in":28800}`))
		case "/user":
			w.Write([]byte(`{"login":"octo","id":7}`))
		}
	}))
	t.Cleanup(gh.Close)
	s, _, clock := newUnknownTest(t)
	next := gh.Client().Transport
	s.cfg.GitHubURL, s.cfg.APIURL = gh.URL, gh.URL
	s.cfg.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.Path, "/apps/") {
			return apps(r)
		}
		return next.RoundTrip(r)
	})}
	sid := strings.Repeat("6", idLen)
	s.sessionID = func() string { return sid }
	state := strings.Repeat("b", idLen)
	r := httptest.NewRequest(http.MethodGet, "/auth/callback?code=x&state="+state, nil)
	r.AddCookie(&http.Cookie{Name: "mp_state", Value: state + ".Lw"})
	w := httptest.NewRecorder()
	s.Callback(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("sign-in answered %d: %s", w.Code, w.Body)
	}
	return s, sid, clock
}

func appOwnerAnswer(r *http.Request, code int, body string) *http.Response {
	return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}
}

// #2316: of two reads that both found the kept answer old, a slower one
// that fails never replaces the success the other kept since it started;
// a failure that started after the success still replaces it.
func TestAppOwnerSlowFailureKeepsNewerSuccess(t *testing.T) {
	t.Parallel()
	var reads atomic.Int64
	arrived, release := make(chan struct{}), make(chan struct{})
	s, sid, clock := appOwnerTest(t, func(r *http.Request) (*http.Response, error) {
		switch reads.Add(1) {
		case 1: // the slow read: fails once the other has kept its answer
			close(arrived)
			<-release
			return appOwnerAnswer(r, http.StatusInternalServerError, ""), nil
		case 2:
			return appOwnerAnswer(r, http.StatusOK, `{"owner":{"login":"acme","id":42,"type":"Organization"}}`), nil
		default:
			return appOwnerAnswer(r, http.StatusInternalServerError, ""), nil
		}
	})

	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)                 // the slow read ends even if the test stops early
	slowDone := make(chan error, 1) // and never blocks on sending
	go func() {
		_, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app")
		slowDone <- err
	}()
	<-arrived
	clock.Add(int64(time.Second))
	if o, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err != nil || o.Login != "acme" {
		t.Fatalf("the fast read got %+v, %v; want acme", o, err)
	}
	free()
	if err := <-slowDone; err == nil {
		t.Fatal("the slow read's 500 gave an owner")
	}
	o, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app")
	if err != nil || o.Login != "acme" || o.ID != 42 {
		t.Fatalf("after the slow failure: %+v, %v; want the newer success kept", o, err)
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("%d reads from GitHub, want 2", n)
	}

	// Nothing looser: once the success is old, a failure read after it
	// is kept, and means the owner isn't known.
	clock.Add(int64(appOwnerTTL))
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("a failed read gave an owner")
	}
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("the kept failure gave an owner")
	}
	if n := reads.Load(); n != 3 {
		t.Fatalf("%d reads from GitHub, want 3 (the failure kept)", n)
	}
}

// #2327: of two reads that both found the kept answer old, a slower one
// that succeeds never replaces the failure a read started after it kept:
// the read started last wins, so a failed read is never undone by an
// older answer.
func TestAppOwnerSlowSuccessKeepsNewerFailure(t *testing.T) {
	t.Parallel()
	var reads atomic.Int64
	arrived, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	s, sid, clock := appOwnerTest(t, func(r *http.Request) (*http.Response, error) {
		switch reads.Add(1) {
		case 1: // the slow read: succeeds once the other has kept its failure
			close(arrived)
			<-release
			return appOwnerAnswer(r, http.StatusOK, `{"owner":{"login":"acme","id":42,"type":"Organization"}}`), nil
		case 2:
			return appOwnerAnswer(r, http.StatusInternalServerError, ""), nil
		default:
			return appOwnerAnswer(r, http.StatusOK, `{"owner":{"login":"acme","id":42,"type":"Organization"}}`), nil
		}
	})

	slowDone := make(chan error, 1)
	go func() {
		_, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app")
		slowDone <- err
	}()
	<-arrived
	clock.Add(int64(time.Second))
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("the fast read's 500 gave an owner")
	}
	free()
	if err := <-slowDone; err != nil {
		t.Fatalf("the slow read: %v; want acme", err)
	}
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("after the slow success: an owner; want the newer failure kept")
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("%d reads from GitHub, want 2 (the failure kept)", n)
	}

	// Once the failure is old, the next read is kept again.
	clock.Add(int64(appOwnerFailTTL))
	if o, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err != nil || o.Login != "acme" {
		t.Fatalf("a read after the failure aged: %+v, %v; want acme", o, err)
	}
}

// #2356: when the App's slug changes while a read of the old one is in
// flight, that older read finishing last doesn't replace the newer slug's
// answer: only the read number decides.
func TestAppOwnerOlderReadOfOldSlugKeepsNewer(t *testing.T) {
	t.Parallel()
	var reads atomic.Int64
	arrived, release := make(chan struct{}), make(chan struct{})
	free := sync.OnceFunc(func() { close(release) })
	t.Cleanup(free)
	s, sid, _ := appOwnerTest(t, func(r *http.Request) (*http.Response, error) {
		reads.Add(1)
		if strings.HasSuffix(r.URL.Path, "/old-app") {
			close(arrived)
			<-release
			return appOwnerAnswer(r, http.StatusOK, `{"owner":{"login":"acme","id":42,"type":"Organization"}}`), nil
		}
		return appOwnerAnswer(r, http.StatusOK, `{"owner":{"login":"beta","id":43,"type":"Organization"}}`), nil
	})

	slowDone := make(chan error, 1)
	go func() {
		_, err := s.AppOwner(context.Background(), cookieRequest(sid), "old-app")
		slowDone <- err
	}()
	<-arrived
	if o, err := s.AppOwner(context.Background(), cookieRequest(sid), "new-app"); err != nil || o.Login != "beta" {
		t.Fatalf("the new slug's read got %+v, %v; want beta", o, err)
	}
	free()
	if err := <-slowDone; err != nil {
		t.Fatalf("the old slug's read: %v; want acme", err)
	}
	if o, err := s.AppOwner(context.Background(), cookieRequest(sid), "new-app"); err != nil || o.Login != "beta" || o.ID != 43 {
		t.Fatalf("after the old read finished: %+v, %v; want beta kept", o, err)
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("%d reads from GitHub, want 2 (the new slug's answer kept)", n)
	}
}

// #2316: a real GitHub failure (a 500) whose caller went away just after
// is kept for appOwnerFailTTL, as any failure is.
func TestAppOwnerFailureKeptThoughCallerLeft(t *testing.T) {
	t.Parallel()
	var reads atomic.Int64
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s, sid, clock := appOwnerTest(t, func(r *http.Request) (*http.Response, error) {
		reads.Add(1)
		cancel() // the caller goes away once GitHub has answered
		return appOwnerAnswer(r, http.StatusInternalServerError, ""), nil
	})
	if _, err := s.AppOwner(ctx, cookieRequest(sid), "mergepace-app"); err == nil || errors.Is(err, context.Canceled) {
		t.Fatalf("read answered %v; want GitHub's 500", err)
	}
	if ctx.Err() == nil {
		t.Fatal("the caller didn't go away: the test checks nothing")
	}
	clock.Add(int64(appOwnerFailTTL - time.Second))
	if _, err := s.AppOwner(context.Background(), cookieRequest(sid), "mergepace-app"); err == nil {
		t.Fatal("the kept failure gave an owner")
	}
	if n := reads.Load(); n != 1 {
		t.Fatalf("%d reads from GitHub, want 1: the 500 wasn't kept", n)
	}
}

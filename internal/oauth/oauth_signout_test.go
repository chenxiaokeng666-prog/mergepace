package oauth

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// #1646: a code used a second time is refused and ends the sign-in made
// from its first use: its refresh and access tokens stop at once.
func TestCodeReuseEndsItsSignIn(t *testing.T) {
	t.Parallel()
	for _, withDB := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "database"}[withDB], func(t *testing.T) {
			t.Parallel()
			s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
			now := time.Now()
			s.Now = func() time.Time { return now }
			if withDB {
				db := newMemBackend()
				s.UseDatabase(func() Backend { return db }, plainSealer{})
			}
			f := newCodeFlow(t, s, now)
			access, refresh := tokens(t, f.exchange())
			if _, err := s.Verify(access); err != nil {
				t.Fatalf("a fresh token was refused: %v", err)
			}
			if w := f.exchange(); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_grant") {
				t.Fatalf("a code used twice: %d %s, want invalid_grant", w.Code, w.Body)
			}
			if w := f.refresh(refresh); w.Code != http.StatusBadRequest {
				t.Fatalf("the refresh token of the first use still works: %d %s", w.Code, w.Body)
			}
			if _, err := s.Verify(access); err == nil {
				t.Fatal("the access token of the first use still works")
			}
		})
	}
}

// #1646: two uses of one code at once: one gets tokens, the other
// invalid_grant, and whichever comes second ends the grant, so the tokens
// handed out never work, however the two interleave.
func TestCodeReuseRace(t *testing.T) {
	t.Parallel()
	for _, withDB := range []bool{false, true} {
		t.Run(map[bool]string{false: "memory", true: "database"}[withDB], func(t *testing.T) {
			t.Parallel()
			for range 20 {
				s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
				now := time.Now()
				s.Now = func() time.Time { return now }
				if withDB {
					db := newMemBackend()
					s.UseDatabase(func() Backend { return db }, plainSealer{})
				}
				f := newCodeFlow(t, s, now)
				answers := make([]*httptest.ResponseRecorder, 4)
				var wg sync.WaitGroup
				for i := range answers {
					wg.Go(func() { answers[i] = f.exchange() })
				}
				wg.Wait()
				ok := 0
				for _, w := range answers {
					if w.Code != http.StatusOK {
						continue
					}
					ok++
					access, refresh := tokens(t, w)
					if r := f.refresh(refresh); r.Code == http.StatusOK {
						t.Fatal("a refresh token from a code used more than once works")
					}
					if _, err := s.Verify(access); err == nil {
						t.Fatal("an access token from a code used more than once works")
					}
				}
				if ok != 1 {
					t.Fatalf("%d uses of one code got tokens, want 1", ok)
				}
			}
		})
	}
}

// A connector sign-in allowed before the person signed out everywhere is
// refused when its app comes for the tokens (#978): signing out everywhere
// ends sign-ins in progress too. One allowed after it works.
func TestSignOutEverywhereEndsSignInsInProgress(t *testing.T) {
	t.Parallel()
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	now := time.Now()
	s.Now = func() time.Time { return now }
	db := newMemBackend()
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	f := newCodeFlow(t, s, now)
	db.mu.Lock()
	db.signedOut = map[int64]time.Time{1: now.Add(time.Second)}
	db.mu.Unlock()
	if w := f.exchange(); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_grant") || !strings.Contains(w.Body.String(), "connect it again") {
		t.Fatalf("a sign-in allowed before signing out everywhere: %d %s, want invalid_grant saying to connect again", w.Code, w.Body)
	}
	now = now.Add(time.Minute)
	if w := newCodeFlow(t, s, now).exchange(); w.Code != http.StatusOK {
		t.Fatalf("a sign-in allowed after signing out everywhere: %d %s", w.Code, w.Body)
	}
}

// Two copies sharing a database, A's clock 5 seconds ahead of B's, octo
// signed in while live is true.
func skewedCopies(db Backend, now time.Time, live *atomic.Bool) (a, b *Server) {
	copyOf := func(skew time.Duration) *Server {
		s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
		s.Now = func() time.Time { return now.Add(skew) }
		s.Check = func(*http.Request) (*User, Refusal) {
			if live.Load() {
				return &User{Login: "octo", ID: 1}, RefusalEnded
			}
			return nil, RefusalEnded
		}
		s.UseDatabase(func() Backend { return db }, plainSealer{})
		return s
	}
	return copyOf(5 * time.Second), copyOf(0)
}

// #2096: an app allowed on one copy just before "Sign out everywhere" on
// another copy whose clock is behind is still refused: the sign-out mark
// decides, not the clocks. And one allowed after signing out everywhere on
// a copy whose clock is ahead works.
func TestSignOutEverywhereOnASkewedCopyEndsAllow(t *testing.T) {
	t.Parallel()
	db := newMemBackend()
	now := time.Now()
	var live atomic.Bool
	live.Store(true)
	a, b := skewedCopies(db, now, &live)
	client, err := a.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	if err != nil {
		t.Fatal(err)
	}
	v := strings.Repeat("v", 43)

	code, w := allowAs(t, a, client, v)
	if code == "" {
		t.Fatalf("Allow: %d %s", w.Code, w.Body)
	}
	// Signed out everywhere on B (its clock 5 seconds behind A's), then
	// the app collects the sign-in from B.
	live.Store(false)
	db.signOut(1, b.Now())
	f := codeFlow{s: b, client: client, code: code, verifier: v}
	if w := f.exchange(); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_grant") || !strings.Contains(w.Body.String(), "connect it again") {
		t.Fatalf("a sign-in allowed before signing out everywhere on a copy with a slower clock: %d %s, want invalid_grant", w.Code, w.Body)
	}

	// Signed out everywhere on A (ahead), signed in again, allowed on B.
	db.signOut(1, a.Now())
	live.Store(true)
	code, w = allowAs(t, b, client, v)
	if code == "" {
		t.Fatalf("Allow after signing in again: %d %s", w.Code, w.Body)
	}
	f = codeFlow{s: a, client: client, code: code, verifier: v}
	if w := f.exchange(); w.Code != http.StatusOK {
		t.Fatalf("a sign-in allowed after signing out everywhere on a copy with a faster clock: %d %s", w.Code, w.Body)
	}
}

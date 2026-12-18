package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// An access token stops working once its sign-in ends, at once: in memory
// and with a database (#1666, #978).
func TestAccessTokenFollowsItsGrant(t *testing.T) {
	t.Parallel()
	u := &User{Login: "octo", ID: 1}
	ctx := context.Background()
	access := func(out map[string]any) string { return out["access_token"].(string) }

	t.Run("memory", func(t *testing.T) {
		t.Parallel()
		s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
		now := time.Now()
		s.Now = func() time.Time { return now }
		gid, _ := s.newGrant(ctx, 1, now, now.Add(GrantTTL))
		first, _ := s.issue(u, "c", gid, 1, now, now)
		if _, err := s.Verify(access(first)); err != nil {
			t.Fatalf("a fresh token was refused: %v", err)
		}
		c1, _ := s.open("refresh", first["refresh_token"].(string))
		second, ok := s.rotate(ctx, c1, "c", now)
		if !ok {
			t.Fatal("refresh failed")
		}
		now = now.Add(time.Minute)
		if _, ok := s.rotate(ctx, c1, "c", now); ok { // an old refresh token came back
			t.Fatal("an old refresh token worked")
		}
		for name, out := range map[string]map[string]any{"first": first, "second": second} {
			if _, err := s.Verify(access(out)); err == nil {
				t.Fatalf("the %s access token still works after its sign-in ended", name)
			}
		}
		// Dropped by the per-person cap.
		gid, _ = s.newGrant(ctx, 1, now, now.Add(GrantTTL))
		out, _ := s.issue(u, "c", gid, 1, now, now)
		for i := 0; i < maxGrantsPerUser; i++ {
			at := now.Add(time.Duration(i+1) * time.Second)
			s.newGrant(ctx, 1, at, at.Add(GrantTTL))
		}
		if _, err := s.Verify(access(out)); err == nil {
			t.Fatal("an access token of a dropped connection still works")
		}
	})

	t.Run("database", func(t *testing.T) {
		t.Parallel()
		db := newMemBackend()
		s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
		now := time.Now()
		s.Now = func() time.Time { return now }
		s.UseDatabase(func() Backend { return db }, plainSealer{})
		gid, _ := s.newGrant(ctx, 1, now, now.Add(GrantTTL))
		out, _ := s.issue(u, "c", gid, 1, now, now)
		if _, err := s.Verify(access(out)); err != nil {
			t.Fatalf("a fresh token was refused: %v", err)
		}
		db.mu.Lock()
		g := db.grants[gid]
		g.Ended = true
		db.grants[gid] = g
		db.mu.Unlock()
		if _, err := s.Verify(access(out)); err == nil {
			t.Fatal("the token still works after its sign-in ended (the row is read on every call, #978)")
		}
		// Unknown to the database (dropped over the limits).
		gid, _ = s.newGrant(ctx, 1, now, now.Add(GrantTTL))
		out, _ = s.issue(u, "c", gid, 1, now, now)
		db.mu.Lock()
		delete(db.grants, gid)
		db.mu.Unlock()
		if _, err := s.Verify(access(out)); err == nil {
			t.Fatal("a token of an unknown sign-in works")
		}
		// Another person's grant ID in a token is refused.
		gid, _ = s.newGrant(ctx, 2, now, now.Add(GrantTTL))
		out, _ = s.issue(u, "c", gid, 1, now, now)
		if _, err := s.Verify(access(out)); err == nil {
			t.Fatal("a token for another person's sign-in works")
		}
		// The database not answering, nothing cached: refused.
		gid, _ = s.newGrant(ctx, 1, now, now.Add(GrantTTL))
		out, _ = s.issue(u, "c", gid, 1, now, now)
		s.db = func() Backend { return failingGrants{db} }
		if _, err := s.Verify(access(out)); !errors.Is(err, ErrCantCheck) {
			t.Fatalf("a token while its sign-in couldn't be checked: %v, want ErrCantCheck", err)
		}
		// Not connected to the database: refused the same way.
		s.db = func() Backend { return nil }
		if _, err := s.Verify(access(out)); !errors.Is(err, ErrCantCheck) {
			t.Fatalf("a token while the database isn't connected: %v, want ErrCantCheck", err)
		}
		// The check only reads: it never takes the grant's lock.
		s.db = func() Backend { return lockFreeGrants{db} }
		if u, err := s.Verify(access(out)); err != nil || u.ID != 1 {
			t.Fatalf("checking a token locked its grant: %v", err)
		}
	})
}

// A token without a sign-in (grant) is refused: every token is checked
// against its sign-in's row, so "Sign out everywhere" stops it (#978).
// Such tokens were made only before #1666 and lasted AccessTTL.
func TestAccessTokenWithoutGrantIsRefused(t *testing.T) {
	t.Parallel()
	for _, withDB := range []bool{false, true} {
		s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
		now := time.Now()
		s.Now = func() time.Time { return now }
		if withDB {
			db := newMemBackend()
			s.UseDatabase(func() Backend { return db }, plainSealer{})
		}
		old, err := s.seal(sealed{Kind: "access", ID: randomID(), Exp: now.Add(AccessTTL).Unix(), User: &User{Login: "octo", ID: 1}, Client: "c"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Verify(old); err == nil {
			t.Fatalf("database %v: a token without a sign-in worked", withDB)
		}
	}
}

// failingGrants is a database whose grant lookups fail.
type failingGrants struct{ *memBackend }

func (failingGrants) UpdateGrant(context.Context, string, time.Time, func(*Grant) bool) (bool, error) {
	return false, errors.New("down")
}

func (failingGrants) Grant(context.Context, string, time.Time) (Grant, bool, error) {
	return Grant{}, false, errors.New("down")
}

// lockFreeGrants is a database whose grants can only be read: a locked
// update fails.
type lockFreeGrants struct{ *memBackend }

func (lockFreeGrants) UpdateGrant(context.Context, string, time.Time, func(*Grant) bool) (bool, error) {
	return false, errors.New("locked")
}

// newGrant starts a grant for user without a code, as spending one would:
// in memory with no code limit, so tests can make many.
func (s *Server) newGrant(ctx context.Context, user int64, now, exp time.Time) (string, error) {
	if db, err := s.backend(); err != nil {
		return "", err
	} else if db != nil {
		gid := randomID()
		return gid, db.SpendCode(ctx, randomID(), now.Add(CodeTTL), gid, Grant{User: user, Gen: 1, Created: now, Expires: exp}, now, maxCodesPerUser, maxGrantsPerUser)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gc(now)
	gid := randomID()
	s.addGrant(gid, &grant{user: user, gen: 1, created: now, exp: exp})
	return gid, nil
}

// codeFlow is a registered client and a code for it, exchanged at the
// token endpoint.
type codeFlow struct {
	s        *Server
	client   string
	code     string
	verifier string
}

func newCodeFlow(t *testing.T, s *Server, now time.Time) codeFlow {
	t.Helper()
	client, err := s.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	if err != nil {
		t.Fatal(err)
	}
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	code, err := s.seal(sealed{Kind: "code", ID: randomID(), Exp: now.Add(CodeTTL).Unix(), User: &User{Login: "octo", ID: 1},
		Client: client, URIs: []string{"https://app.example/cb"}, PKCE: base64.RawURLEncoding.EncodeToString(sum[:]), Auth: now.Unix()})
	if err != nil {
		t.Fatal(err)
	}
	return codeFlow{s: s, client: client, code: code, verifier: verifier}
}

func (f codeFlow) post(form url.Values) *httptest.ResponseRecorder {
	form.Set("client_id", f.client)
	req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	f.s.token(w, req)
	return w
}

func (f codeFlow) exchange() *httptest.ResponseRecorder {
	return f.post(url.Values{"grant_type": {"authorization_code"}, "code": {f.code},
		"redirect_uri": {"https://app.example/cb"}, "code_verifier": {f.verifier}})
}

func (f codeFlow) refresh(tok string) *httptest.ResponseRecorder {
	return f.post(url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok}})
}

func tokens(t *testing.T, w *httptest.ResponseRecorder) (access, refresh string) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("token endpoint: %d %s", w.Code, w.Body)
	}
	var out struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out.Access, out.Refresh
}

// #1646: without a database, a restart ends every connector sign-in. A
// refresh token already replaced before the restart (copied by someone)
// and an access token from before it are refused, not taken back at the
// generation they claim.
func TestRestartWithoutDatabaseEndsSignIns(t *testing.T) {
	t.Parallel()
	root := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	before := New("https://m.example", root)
	before.Now = func() time.Time { return now }
	f := newCodeFlow(t, before, now)
	access, stolen := tokens(t, f.exchange())
	_, latest := tokens(t, f.refresh(stolen))

	now = now.Add(time.Minute)
	after := New("https://m.example", root) // the restart
	after.Now = func() time.Time { return now }
	f.s = after
	for name, tok := range map[string]string{"an already-replaced": stolen, "the latest": latest} {
		if w := f.refresh(tok); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_grant") {
			t.Fatalf("%s refresh token from before the restart: %d %s, want invalid_grant", name, w.Code, w.Body)
		}
	}
	if _, err := after.Verify(access); err == nil {
		t.Fatal("an access token from before the restart works")
	}
	// Signing in again works as usual.
	g := newCodeFlow(t, after, now)
	a, _ := tokens(t, g.exchange())
	if _, err := after.Verify(a); err != nil {
		t.Fatalf("a new sign-in after the restart was refused: %v", err)
	}
}

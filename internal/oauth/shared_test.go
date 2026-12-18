package oauth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// memBackend is a Backend in memory, shared by the copies of a test.
type memBackend struct {
	mu     sync.Mutex
	codes  map[string]memCode
	grants map[string]Grant
	down   bool
	// signedOut: when each person last signed out everywhere.
	signedOut map[int64]time.Time
	// onMark, when set, runs as SignOutMark starts (without the lock).
	onMark func()
}

// signOut records that user signed out everywhere at at (that copy's clock).
func (m *memBackend) signOut(user int64, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.signedOut == nil {
		m.signedOut = map[int64]time.Time{}
	}
	m.signedOut[user] = at
}

// markOf is user's sign-out mark. Call with m.mu held.
func (m *memBackend) markOf(user int64) string {
	if at, ok := m.signedOut[user]; ok {
		return at.Format(time.RFC3339Nano)
	}
	return "never"
}

// SignOutMark reads user's sign-out mark, as SignOutMarker.
func (m *memBackend) SignOutMark(_ context.Context, user int64) (string, error) {
	if m.onMark != nil {
		m.onMark()
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return "", errors.New("down")
	}
	return m.markOf(user), nil
}

// memCode is a used code: its person and the grant made from it.
type memCode struct {
	user  int64
	grant string
}

func newMemBackend() *memBackend {
	return &memBackend{codes: map[string]memCode{}, grants: map[string]Grant{}}
}

func (m *memBackend) SpendCode(_ context.Context, id string, _ time.Time, gid string, g Grant, _ time.Time, codesPerUser, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return errors.New("down")
	}
	if c, ok := m.codes[id]; ok {
		if first, ok := m.grants[c.grant]; ok {
			first.Ended, first.Last, first.LastAt = true, nil, time.Time{}
			m.grants[c.grant] = first
		}
		return ErrCodeUsed
	}
	n := 0
	for _, c := range m.codes {
		if c.user == g.User {
			n++
		}
	}
	if n >= codesPerUser {
		return ErrTooManyCodes
	}
	if g.SignOut != "" {
		if g.SignOut != m.markOf(g.User) {
			return ErrSignedOut
		}
	} else if at, ok := m.signedOut[g.User]; ok && !g.Approved.After(at) {
		return ErrSignedOut
	}
	m.codes[id] = memCode{user: g.User, grant: gid}
	m.grants[gid] = g
	return nil
}

func (m *memBackend) UpdateGrant(_ context.Context, id string, now time.Time, fn func(g *Grant) bool) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[id]
	if !ok || !now.Before(g.Expires) {
		return false, nil
	}
	if fn(&g) {
		m.grants[id] = g
	}
	return true, nil
}

// Grant reads grant id, as Backend.Grant.
func (m *memBackend) Grant(_ context.Context, id string, now time.Time) (Grant, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.down {
		return Grant{}, false, errors.New("down")
	}
	g, ok := m.grants[id]
	if !ok || !now.Before(g.Expires) {
		return Grant{}, false, nil
	}
	return g, true, nil
}

type plainSealer struct{}

func (plainSealer) Seal(id, plain string) []byte { return []byte(id + "|" + plain) }
func (plainSealer) Open(id string, b []byte) (string, error) {
	rest, ok := strings.CutPrefix(string(b), id+"|")
	if !ok {
		return "", errors.New("can't open")
	}
	return rest, nil
}

// A code spent on one copy is spent on all; a refresh token rotated on one
// copy is old on the others (a racing refresh within Grace gets the same
// answer; later, it ends the sign-in everywhere).
func TestGrantsAcrossCopies(t *testing.T) {
	db := newMemBackend()
	root := []byte("0123456789abcdef0123456789abcdef")
	now := time.Now()
	copyOf := func() *Server {
		s := New("https://m.example", root)
		s.Now = func() time.Time { return now }
		s.UseDatabase(func() Backend { return db }, plainSealer{})
		return s
	}
	a, b := copyOf(), copyOf()
	ctx := context.Background()
	exp := now.Add(CodeTTL).Unix()
	gid, err := a.spendCode(ctx, "code", 1, exp, now, now, now.Add(GrantTTL), "", "")
	if err != nil {
		t.Fatal(err)
	}
	u := &User{Login: "octo", ID: 1}
	first, _ := a.issue(u, "c", gid, 1, now, now)
	c1, _ := a.open("refresh", first["refresh_token"].(string))
	if _, err := b.spendCode(ctx, "code", 1, exp, now, now, now.Add(GrantTTL), "", ""); !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("a code used on A worked on B: %v", err)
	}
	if _, ok := b.rotate(ctx, c1, "c", now); ok {
		t.Fatal("the sign-in made from a code used again on B still works")
	}
	gid, _ = a.newGrant(ctx, 1, now, now.Add(GrantTTL))
	first, _ = a.issue(u, "c", gid, 1, now, now)
	c1, _ = a.open("refresh", first["refresh_token"].(string))
	second, ok := b.rotate(ctx, c1, "c", now)
	if !ok {
		t.Fatal("a sign-in made on A couldn't refresh on B")
	}
	if again, ok := a.rotate(ctx, c1, "c", now.Add(time.Second)); !ok || again["refresh_token"] != second["refresh_token"] {
		t.Fatal("a racing refresh on A didn't get B's answer")
	}
	now = now.Add(time.Minute)
	if _, ok := a.rotate(ctx, c1, "c", now); ok {
		t.Fatal("an old refresh token worked after Grace")
	}
	c2, _ := b.open("refresh", second["refresh_token"].(string))
	if _, ok := b.rotate(ctx, c2, "c", now); ok {
		t.Fatal("the sign-in didn't end everywhere")
	}
	// The database not connected: refused, never checked in memory alone.
	a.db = func() Backend { return nil }
	if _, err := a.spendCode(ctx, "other", 1, exp, now, now, now.Add(GrantTTL), "", ""); err == nil {
		t.Fatal("a code was taken without the database")
	}
}

// Exchanging a code while the database doesn't answer is "try again"
// (503 temporarily_unavailable), as a refresh is, not a refused code: the
// code still works once the database answers (#1258).
func TestCodeExchangeWhileDatabaseDown(t *testing.T) {
	db := newMemBackend()
	db.down = true
	now := time.Now()
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	s.Now = func() time.Time { return now }
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	client, _ := s.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
	verifier := strings.Repeat("v", 43)
	sum := sha256.Sum256([]byte(verifier))
	code, _ := s.seal(sealed{Kind: "code", ID: randomID(), Exp: now.Add(CodeTTL).Unix(), User: &User{Login: "octo", ID: 1},
		Client: client, URIs: []string{"https://app.example/cb"}, PKCE: base64.RawURLEncoding.EncodeToString(sum[:]), Auth: now.Unix()})
	exchange := func() *httptest.ResponseRecorder {
		form := url.Values{"grant_type": {"authorization_code"}, "client_id": {client}, "code": {code},
			"redirect_uri": {"https://app.example/cb"}, "code_verifier": {verifier}}
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.token(w, req)
		return w
	}
	if w := exchange(); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "temporarily_unavailable") {
		t.Fatalf("database down: %d %s, want 503 temporarily_unavailable", w.Code, w.Body)
	}
	if len(db.codes) != 0 || len(db.grants) != 0 {
		t.Fatal("something was saved while the database was down")
	}
	db.mu.Lock()
	db.down = false
	db.mu.Unlock()
	if w := exchange(); w.Code != http.StatusOK {
		t.Fatalf("once the database answers: %d %s, want the code to work", w.Code, w.Body)
	}
}

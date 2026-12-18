package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/access"
)

func TestNewChecksConfig(t *testing.T) {
	bad := []Config{
		{ClientSecret: "s", PublicURL: "https://x.example"},
		{ClientID: "c", PublicURL: "https://x.example"},
		{ClientID: "c", ClientSecret: "s"},
		{ClientID: "c", ClientSecret: "s", PublicURL: "ftp://x.example"},
		{ClientID: "c", ClientSecret: "s", PublicURL: "x.example"},
	}
	for _, c := range bad {
		if _, err := New(c); err == nil {
			t.Errorf("accepted %+v", c)
		}
	}
	for in, want := range map[string]string{
		"https://x.example/some/path":   "https://x.example",
		"https://Mergepace.Example:443": "https://mergepace.example",
		"http://localhost:80":           "http://localhost",
		"https://x.example:8443":        "https://x.example:8443",
		"https://mergepace.example":     "https://mergepace.example",
		"http://localhost:8080":         "http://localhost:8080",
		"http://LocalHost:8080":         "http://localhost:8080",
		"http://127.0.0.1:8080":         "http://127.0.0.1:8080",
		"http://[::1]:8080":             "http://[::1]:8080",
	} {
		s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: in})
		if err != nil || s.PublicURL() != want {
			t.Errorf("PublicURL(%q) = %v %v, want %q", in, s, err, want)
		}
	}
	// http only on this machine: a sibling host could plant the state
	// cookie, which has no __Host- prefix without https.
	const httpErr = "MERGEPACE_PUBLIC_URL must start with https:// for GitHub sign-in (http:// only works for localhost); put Mergepace behind https and set the address people open"
	for _, in := range []string{"http://mergepace.example", "http://10.0.0.5", "http://mergepace.example:8080", "http://localhost.example", "http://127.0.0.1.example"} {
		_, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: in})
		if err == nil || err.Error() != httpErr {
			t.Errorf("New(%q) error = %v, want %q", in, err, httpErr)
		}
	}
	s, _ := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "https://x.example"})
	if !s.Secure() || s.sessionName() != "__Host-mp_session" || s.stateName() != "__Host-mp_state" {
		t.Fatalf("https cookies: secure %v, names %q %q", s.Secure(), s.sessionName(), s.stateName())
	}
}

func TestSafeNext(t *testing.T) {
	for p, want := range map[string]bool{
		"/":                    true,
		"/replay/abc?x=1":      true,
		"":                     false,
		"//evil.example":       false,
		"/\\evil.example":      false,
		"https://evil.example": false,
		"/a\r\nSet-Cookie: x":  false,
		"/\t/evil.example":     false,
		"/\t\\evil.example":    false,
		"/a\\b":                false,
		"/%2F%2Fevil":          false,
		"/x\x7f":               false,
	} {
		if got := SafeNext(p); got != want {
			t.Errorf("SafeNext(%q) = %v, want %v", p, got, want)
		}
	}
}

// Session IDs of the form Mergepace makes (randomID); a cookie of any
// other form is ignored.
var (
	testSID = strings.Repeat("5", 64)
	idA     = strings.Repeat("a", 64)
	idB     = strings.Repeat("b", 64)
)

// countBackend counts the database calls about existing sessions.
type countBackend struct {
	memBackend
	loads, deletes atomic.Int32
}

func (c *countBackend) LoadSignIn(ctx context.Context, id string, now time.Time) (SavedSession, bool, error) {
	c.loads.Add(1)
	return c.memBackend.LoadSignIn(ctx, id, now)
}

func (c *countBackend) DeleteSignIn(ctx context.Context, id string) error {
	c.deletes.Add(1)
	return c.memBackend.DeleteSignIn(ctx, id)
}

func TestValidID(t *testing.T) {
	t.Parallel()
	if id := randomID(); len(id) != idLen || !ValidID(id) || !ValidID(strings.Repeat("0123456789abcdef", 4)) {
		t.Fatal("a session ID Mergepace makes is refused")
	}
	for _, v := range []string{"", "sid", strings.Repeat("a", 63), strings.Repeat("a", 65),
		strings.Repeat("A", 64), strings.Repeat("a", 63) + "g", strings.Repeat("a", 63) + " "} {
		if ValidID(v) {
			t.Errorf("ValidID(%q) = true", v)
		}
	}
}

// newUnknownTest is a Sessions with a database counting its reads and a
// clock the test moves.
func newUnknownTest(t *testing.T) (*Sessions, *countBackend, *atomic.Int64) {
	t.Helper()
	var clock atomic.Int64
	clock.Store(time.Date(2026, 11, 13, 9, 0, 0, 0, time.UTC).UnixNano())
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080",
		Now: func() time.Time { return time.Unix(0, clock.Load()).UTC() }})
	if err != nil {
		t.Fatal(err)
	}
	db := &countBackend{memBackend: memBackend{rows: map[string]SavedSession{}}}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	return s, db, &clock
}

func cookieRequest(sid string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: sid})
	return r
}

// ThisMachine is the one rule for where plain http is allowed: localhost
// and loopback IPs only.
func TestThisMachine(t *testing.T) {
	t.Parallel()
	for host, want := range map[string]bool{
		"localhost": true, "LocalHost": true, "127.0.0.1": true, "127.1.2.3": true, "::1": true,
		"": false, "0.0.0.0": false, "::": false, "10.0.0.1": false, "localhost.example": false, "mergepace.example": false,
	} {
		if got := ThisMachine(host); got != want {
			t.Errorf("ThisMachine(%q) = %v, want %v", host, got, want)
		}
	}
}

// companyCopy is a server copy keeping sessions in db, with the clock
// *now.
func companyCopy(t *testing.T, db *memBackend, now *time.Time) *Sessions {
	t.Helper()
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080", Now: func() time.Time { return *now }})
	if err != nil {
		t.Fatal(err)
	}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	return s
}

// acmeSignIn is a sign-in through organization acme's own provider.
func acmeSignIn(at time.Time) AccountSignIn {
	return AccountSignIn{
		Identity: Identity{Provider: "p-acme", Issuer: "t1", Subject: "oid-1", Display: "Ana Lima"},
		SignIn:   access.SignIn{Provider: "p-acme", Org: access.Org("o-1", "acme"), Tenant: "t1", At: at, Groups: []string{"g-eng"}},
		Started:  at,
	}
}

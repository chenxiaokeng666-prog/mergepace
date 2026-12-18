package oauth

import (
	"bytes"
	"net/http"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// Rotating MERGEPACE_TOKEN_KEY (#3287; docs/design/trust, "Rotating server
// secrets"): connector clients, codes and tokens made with the old key A
// keep working on a server with current B and old A, with every other
// check unchanged; what it makes is made with B; once A is removed they
// fail.
func TestOldKeyDuringRotation(t *testing.T) {
	t.Parallel()
	rootA := []byte("0123456789abcdef0123456789abcdef")
	rootB := []byte("fedcba9876543210fedcba9876543210")
	db := newMemBackend()
	now := time.Now()
	server := func(s *Server) *Server {
		s.Now = func() time.Time { return now }
		s.UseDatabase(func() Backend { return db }, plainSealer{})
		return s
	}
	a := server(New("https://m.example", rootA))
	f := newCodeFlow(t, a, now)
	access, refresh := tokens(t, f.exchange())
	unspent := newCodeFlow(t, a, now) // allowed before the rotation, exchanged during it

	rotating := server(NewWithOld("https://m.example", rootB, rootA))
	b := server(New("https://m.example", rootB))
	if u, err := rotating.Verify(access); err != nil || u.Login != "octo" {
		t.Fatalf("an access token made with the old key, during the rotation: %v %v", u, err)
	}
	unspent.s = rotating
	newAccess, _ := tokens(t, unspent.exchange())
	f.s = rotating
	refreshed, newRefresh := tokens(t, f.refresh(refresh))
	for name, tok := range map[string]string{"from a code": newAccess, "from a refresh": refreshed} {
		if _, err := b.Verify(tok); err != nil {
			t.Errorf("an access token %s isn't made with the current key: %v", name, err)
		}
		if _, err := a.Verify(tok); err == nil {
			t.Errorf("an access token %s passes the old key alone", name)
		}
	}
	if _, err := b.open("refresh", newRefresh); err != nil {
		t.Error("a refresh token isn't made with the current key")
	}

	// Nothing gets looser under the old key.
	expired, _ := a.seal(sealed{Kind: "access", ID: randomID(), Exp: now.Add(-time.Second).Unix(), User: &User{Login: "octo", ID: 1}, Grant: "g"})
	if _, err := rotating.Verify(expired); err == nil {
		t.Error("an expired access token made with the old key passed")
	}
	if _, err := rotating.Verify(newRefresh); err == nil {
		t.Error("a refresh token passed as an access token")
	}
	oldRefresh, _ := a.seal(sealed{Kind: "refresh", ID: randomID(), Exp: now.Add(time.Hour).Unix(), User: &User{Login: "octo", ID: 1}, Grant: "g"})
	if _, err := rotating.Verify(oldRefresh); err == nil {
		t.Error("a refresh token made with the old key passed as an access token")
	}
	other := New("https://m.example", []byte("another key that is long enough!"))
	third, _ := other.seal(sealed{Kind: "access", ID: randomID(), Exp: now.Add(time.Hour).Unix(), User: &User{Login: "octo", ID: 1}, Grant: "g"})
	if _, err := rotating.Verify(third); err == nil {
		t.Error("an access token made with a third key passed")
	}
	// Signed out: the old key's token stops like any other.
	signedIn := newCodeFlow(t, a, now)
	ended, _ := tokens(t, signedIn.exchange())
	v, err := a.open("access", ended)
	if err != nil {
		t.Fatal(err)
	}
	db.mu.Lock()
	g := db.grants[v.Grant]
	g.Ended = true
	db.grants[v.Grant] = g
	db.mu.Unlock()
	if _, err := rotating.Verify(ended); err == nil {
		t.Error("an access token made with the old key still works after its sign-in ended")
	}

	// The old key removed: what was made with it fails.
	if _, err := b.Verify(access); err == nil {
		t.Error("an access token made with the old key passed after it was removed")
	}
	late := newCodeFlow(t, a, now)
	late.s = b
	if w := late.exchange(); w.Code == http.StatusOK {
		t.Errorf("a code made with the old key was exchanged after it was removed: %s", w.Body)
	}
}

func TestNewWithOldWithoutAnOldKey(t *testing.T) {
	t.Parallel()
	root := []byte("0123456789abcdef0123456789abcdef")
	plain := New("https://m.example", root)
	for name, old := range map[string][]byte{"none": nil, "empty": {}, "the same": root} {
		s := NewWithOld("https://m.example", root, old)
		if s.old != nil || !bytes.Equal(s.key, plain.key) {
			t.Errorf("%s: want the same as New", name)
		}
	}
	s := NewWithOld("https://m.example", root, []byte("fedcba9876543210fedcba9876543210"))
	if !bytes.Equal(s.old, agenttoken.DeriveKey([]byte("fedcba9876543210fedcba9876543210"), "mergepace oauth v1")) {
		t.Error("the old key isn't derived like the current one")
	}
}

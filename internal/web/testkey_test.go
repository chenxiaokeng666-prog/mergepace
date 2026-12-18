package web

import (
	"crypto/rand"
	"crypto/rsa"
	"sync"
	"testing"
)

// testRSAKey is the one 2048-bit RSA key the tests of this package sign with
// (a GitHub App's key, say), made once: making one takes a while, and none
// of these tests needs a key of its own (#2223).
var testRSAKey = sync.OnceValues(func() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) })

// testAppKey is testRSAKey, failing t when it couldn't be made.
func testAppKey(t testing.TB) *rsa.PrivateKey {
	t.Helper()
	key, err := testRSAKey()
	if err != nil {
		t.Fatal(err)
	}
	return key
}

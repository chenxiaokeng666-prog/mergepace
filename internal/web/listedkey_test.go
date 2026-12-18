package web

import (
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
)

// listed adds a key a test just made to app's list of keys (Issued), as
// the server does for every key it makes: a key that isn't listed is
// refused (it can't be told from a cancelled one). Wrap the Make call:
//
//	tok, c, _ := listed(t, app)(app.Tokens.Make("acme/app", "octo", now))
//
// It fails the test when the key can't be made or listed.
func listed(t testing.TB, app *Server) func(string, agenttoken.Claims, error) (string, agenttoken.Claims, error) {
	t.Helper()
	return func(tok string, c agenttoken.Claims, err error) (string, agenttoken.Claims, error) {
		t.Helper()
		if err != nil {
			t.Fatalf("making a key: %v", err)
		}
		if err := app.Issued.Add(c, time.Now()); err != nil {
			t.Fatalf("listing a key: %v", err)
		}
		return tok, c, nil
	}
}

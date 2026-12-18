// Package githubtest is the fake GitHub API for tests: a TLS server, so
// the test's base URL is https:// as the GitHub client requires, and the
// HTTP client that trusts that server's certificate. Only tests import
// it; it uses the standard library alone, so internal/github's own tests
// can use it without an import cycle.
//
// A test builds its client as:
//
//	srv := githubtest.NewServer(t, handler)
//	c := &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
package githubtest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"testing"
)

// Attempts is how many requests github.Client sends for one GET whose
// every answer is a 5xx (or a 429 without a long Retry-After): the first
// try and the integrations base's retries (integration.DefaultRetries).
// A test that counts the requests of a failing read counts this many for
// one call, and a fake fails every attempt of a call by failing this many.
const Attempts = 3

// NewServer starts handler as a TLS server (https://) and closes it when
// t and its subtests finish.
func NewServer(t testing.TB, handler http.Handler) *httptest.Server {
	t.Helper()
	srv := httptest.NewTLSServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

// HTTP is the client to put in a github.Client's HTTP field so that it
// trusts srv's certificate.
func HTTP(srv *httptest.Server) *http.Client {
	return srv.Client()
}

// Proxy forwards each request to srv and trusts its certificate. A fake
// that answers some paths itself and hands the rest to another fake uses it
// instead of httputil.NewSingleHostReverseProxy, which would refuse the
// certificate.
func Proxy(srv *httptest.Server) *httputil.ReverseProxy {
	target, err := url.Parse(srv.URL)
	if err != nil {
		panic(err)
	}
	p := httputil.NewSingleHostReverseProxy(target)
	p.Transport = srv.Client().Transport
	return p
}

// Routes is a fake GitHub that answers each path in the map with that JSON
// body and every other path with 404. It covers the fakes that only return
// fixed answers; a test that needs to count calls or change an answer wraps
// its handler around Routes instead of writing the routes out again.
type Routes map[string]string

// ServeHTTP answers with the body for r's path, or 404.
func (rt Routes) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, ok := rt[r.URL.Path]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	io.WriteString(w, body)
}

// AppHost is the fake GitHub for the GitHub App: the app's slug (when slug
// is not empty), one installation (5) with its access token, and two
// repositories, acme/app and acme/other. It is plain http, as the App's own
// client in tests is built from its address.
func AppHost(t testing.TB, slug string) *httptest.Server {
	t.Helper()
	routes := Routes{
		"/app/installations":                 `[{"id":5}]`,
		"/app/installations/5/access_tokens": `{"token":"ghs_x","expires_at":"2099-01-01T00:00:00Z"}`,
		"/installation/repositories":         `{"repositories":[{"full_name":"acme/app"},{"full_name":"acme/other"}]}`,
	}
	if slug != "" {
		routes["/app"] = `{"slug":"` + slug + `"}`
	}
	srv := httptest.NewServer(routes)
	t.Cleanup(srv.Close)
	return srv
}

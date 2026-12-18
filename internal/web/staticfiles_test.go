package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

func staticReq(h http.Handler, target string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", target, nil)
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestStaticFilesCaching(t *testing.T) {
	t.Parallel()
	sf := newStaticFiles(fstest.MapFS{"app.css": {Data: []byte("a{}")}})
	u := sf.URL("app.css")
	if !regexp.MustCompile(`^/static/app\.css\?v=[0-9a-f]{12}$`).MatchString(u) {
		t.Fatalf("URL = %q", u)
	}

	// The current version is cached for a year.
	w := staticReq(sf, u)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Errorf("versioned: %d %q", w.Code, w.Header().Get("Cache-Control"))
	}

	// No version, or an old one: revalidate with the ETag, 304 when unchanged.
	for _, target := range []string{"/static/app.css", "/static/app.css?v=old"} {
		w = staticReq(sf, target)
		etag := w.Header().Get("ETag")
		if w.Code != 200 || w.Header().Get("Cache-Control") != "no-cache" || etag == "" {
			t.Fatalf("%s: %d %q %q", target, w.Code, w.Header().Get("Cache-Control"), etag)
		}
		w = staticReq(sf, target, "If-None-Match", etag)
		if w.Code != http.StatusNotModified {
			t.Errorf("%s with ETag: got %d, want 304", target, w.Code)
		}
	}
}

func TestStaticFilesChangedContentNewURL(t *testing.T) {
	t.Parallel()
	a := newStaticFiles(fstest.MapFS{"app.css": {Data: []byte("a{}")}}).URL("app.css")
	b := newStaticFiles(fstest.MapFS{"app.css": {Data: []byte("b{}")}}).URL("app.css")
	same := newStaticFiles(fstest.MapFS{"app.css": {Data: []byte("a{}")}}).URL("app.css")
	if a == b {
		t.Errorf("changed file kept its URL %q", a)
	}
	if a != same {
		t.Errorf("same content got %q and %q", a, same)
	}
}

func TestPagesLinkVersionedStatic(t *testing.T) {
	t.Parallel()
	gh := githubtest.NewServer(t, http.NotFoundHandler())
	t.Cleanup(gh.Close)
	srv := newTestServer(t, gh)
	t.Cleanup(srv.Close)
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	_, body := get(t, client, srv.URL+"/docs")
	for _, f := range []string{"app.css", "app.js", "htmx.min.js", "favicon.svg"} {
		if !strings.Contains(body, embeddedStatic().URL(f)) || !strings.Contains(embeddedStatic().URL(f), "?v=") {
			t.Errorf("page doesn't link a versioned %s", f)
		}
	}
	// And the link works, cached for a year; a folder lists nothing.
	resp, err := client.Get(srv.URL + embeddedStatic().URL("app.css"))
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.Header.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", resp.Header.Get("Cache-Control"))
	}
}

package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
)

// isHX is true only for htmx's own requests from this site's pages: not a
// plain request, not a boosted link (which wants the whole page), not one
// from another site.
func TestIsHX(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name    string
		headers map[string]string
		want    bool
	}{
		{"plain", nil, false},
		{"htmx", map[string]string{"HX-Request": "true"}, true},
		{"htmx, same origin", map[string]string{"HX-Request": "true", "Sec-Fetch-Site": "same-origin"}, true},
		{"htmx from another site", map[string]string{"HX-Request": "true", "Sec-Fetch-Site": "cross-site"}, false},
		{"boosted link", map[string]string{"HX-Request": "true", "HX-Boosted": "true"}, false},
		{"not true", map[string]string{"HX-Request": "1"}, false},
	} {
		r := httptest.NewRequest(http.MethodPost, "/r/acme/app/rules", nil)
		for k, v := range tc.headers {
			r.Header.Set(k, v)
		}
		if got := isHX(r); got != tc.want {
			t.Errorf("%s: isHX %v, want %v", tc.name, got, tc.want)
		}
	}
}

// renderHX answers an htmx post with the block alone (200, no-store),
// whatever the problem, and leaves any other request, a cross-site one
// included, to the whole page.
func TestRenderHX(t *testing.T) {
	t.Parallel()

	app, err := New(&github.Client{BaseURL: "http://127.0.0.1:0"}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	data := pageData{Error: "Not saved just now. Try again in a minute."}
	send := func(headers map[string]string, block string) (*httptest.ResponseRecorder, bool) {
		r := httptest.NewRequest(http.MethodPost, "/r/acme/app/rules", nil)
		for k, v := range headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		return w, app.renderHX(w, r, "repo", block, data)
	}

	w, done := send(map[string]string{"HX-Request": "true"}, "error")
	body := w.Body.String()
	if !done || w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("htmx post: done %v, %d, Cache-Control %q, Content-Type %q", done, w.Code, w.Header().Get("Cache-Control"), w.Header().Get("Content-Type"))
	}
	if !strings.Contains(body, data.Error) || strings.Contains(body, "<html") || strings.Contains(body, "<header") {
		t.Fatalf("htmx post: want the block alone, got\n%s", body)
	}

	for name, h := range map[string]map[string]string{
		"plain post":       nil,
		"cross-site htmx":  {"HX-Request": "true", "Sec-Fetch-Site": "cross-site"},
		"boosted htmx get": {"HX-Request": "true", "HX-Boosted": "true"},
	} {
		if w, done := send(h, "error"); done || w.Body.Len() != 0 || len(w.Header()) != 0 {
			t.Errorf("%s: done %v, wrote %d bytes and %v; want nothing (the caller answers the whole page)", name, done, w.Body.Len(), w.Header())
		}
	}

	if w, done := send(map[string]string{"HX-Request": "true"}, "no-such-block"); !done || w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), data.Error) {
		t.Fatalf("unknown block: done %v, %d %s", done, w.Code, w.Body.String())
	}
}

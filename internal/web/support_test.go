package web

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
)

func supportServer(t *testing.T, env string) (*Server, error) {
	t.Helper()
	t.Setenv(supportEnv, env)
	return New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestSupportURLBadValueStopsStart(t *testing.T) {
	for _, v := range []string{"http://x.example", "ftp://x", "support@x.example", "https://", "mailto:"} {
		_, err := supportServer(t, v)
		if err == nil || !strings.Contains(err.Error(), "MERGEPACE_SUPPORT_URL must start with https:// or mailto:") {
			t.Errorf("%q: err = %v", v, err)
		}
	}
}

func TestReportLinkHiddenWithoutAddress(t *testing.T) {
	s, err := supportServer(t, "")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/docs", nil))
	if strings.Contains(rec.Body.String(), "Report a problem") {
		t.Error("link shown without MERGEPACE_SUPPORT_URL")
	}
}

func TestReportLinkHTTPSAsItIs(t *testing.T) {
	s, err := supportServer(t, "https://help.example.com/report?x=1")
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/docs", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `href="https://help.example.com/report?x=1"`) || !strings.Contains(body, "Report a problem") {
		t.Errorf("code %d, link missing in %.300s", rec.Code, body)
	}
}

func TestReportLinkMailtoOpensSupportPage(t *testing.T) {
	s, err := supportServer(t, "mailto:help@example.com")
	if err != nil {
		t.Fatal(err)
	}
	s.Commit = "abc1234def"
	if got := s.reportURL("/docs/hosting"); got != "/support?from=%2Fdocs%2Fhosting" {
		t.Fatalf("reportURL = %q", got)
	}
	// The header links to the page, never to mailto: directly, and the query string is left out.
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/docs?token=secret", nil))
	if body := rec.Body.String(); !strings.Contains(body, `href="/support?from=%2Fdocs"`) || strings.Contains(body, "mailto:") || strings.Contains(body, "token=secret") {
		t.Errorf("header link wrong or leaks the query: %.400s", body)
	}
	// The page shows the address to copy and the email link.
	rec = httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/support?from=/docs/hosting%3Ftoken=secret", nil))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, ">help@example.com</textarea>") || !strings.Contains(body, "Copy") || !strings.Contains(body, "Open in your email app") || strings.Contains(body, "secret") {
		t.Fatalf("code %d, page = %.600s", rec.Code, body)
	}
	i := strings.Index(body, `href="mailto:`)
	if i < 0 {
		t.Fatalf("no mailto link in %.600s", body)
	}
	raw := body[i+len(`href="`):]
	raw = raw[:strings.Index(raw, `"`)]
	u, err := url.Parse(strings.ReplaceAll(raw, "&amp;", "&"))
	if err != nil || u.Scheme != "mailto" || u.Opaque != "help@example.com" {
		t.Fatalf("bad mailto %q: %v", raw, err)
	}
	q := u.Query()
	if q.Get("subject") != "Mergepace: problem on /docs/hosting" {
		t.Errorf("subject = %q", q.Get("subject"))
	}
	if b := q.Get("body"); !strings.Contains(b, "/docs/hosting") || !strings.Contains(b, "abc1234def") {
		t.Errorf("body = %q", b)
	}
}

func TestSupportPageNeedsMailtoAddress(t *testing.T) {
	for _, env := range []string{"", "https://help.example.com/report"} {
		s, err := supportServer(t, env)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/support", nil))
		if rec.Code != http.StatusNotFound {
			t.Errorf("%q: code %d, want 404", env, rec.Code)
		}
	}
}

func TestSupportFromStaysOnThisServer(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{"//evil.example": "/", "https://x": "/", "/a?b=c": "/a", "/x\ny": "/", "/ok": "/ok"} {
		if got := cleanFrom(in); got != want {
			t.Errorf("cleanFrom(%q) = %q, want %q", in, got, want)
		}
	}
}

// The support page links Troubleshooting first and, on the hosted service,
// names the Mergepace team, not "whoever runs this Mergepace".
func TestSupportPageHostedWords(t *testing.T) {
	for _, hosted := range []bool{false, true} {
		s, err := supportServer(t, "mailto:help@example.com")
		if err != nil {
			t.Fatal(err)
		}
		s.Hosted = hosted
		rec := httptest.NewRecorder()
		s.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/support", nil))
		body := rec.Body.String()
		if !strings.Contains(body, `href="/docs/troubleshooting"`) {
			t.Errorf("hosted=%v: no Troubleshooting link in %.600s", hosted, body)
		}
		if got := strings.Contains(body, "whoever runs this Mergepace"); got == hosted {
			t.Errorf("hosted=%v: says whoever runs this Mergepace = %v", hosted, got)
		}
		if got := strings.Contains(body, "the Mergepace team"); got != hosted {
			t.Errorf("hosted=%v: says the Mergepace team = %v", hosted, got)
		}
	}
}

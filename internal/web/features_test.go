package web

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/ghapp"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/store"
)

type fakeCILogins struct{}

func (fakeCILogins) StartsByRun(context.Context, string, string) ([]store.CIStart, error) {
	return nil, nil
}

func (fakeCILogins) UseCIToken(context.Context, string, string, string, time.Time, time.Time) (bool, error) {
	return true, nil
}

func featureNames(fs []Feature) string {
	var n []string
	for _, f := range fs {
		n = append(n, f.Name)
	}
	return strings.Join(n, ",")
}

// A server without a CI sign-in store says approval keys for reviewer runs
// are off, and why.
func TestFeaturesOffNeedsCILoginStore(t *testing.T) {
	t.Parallel()
	s := &Server{}
	var got Feature
	for _, f := range s.featuresOff() {
		if f.Name == "approval keys for reviewer runs" {
			got = f
		}
	}
	if !strings.Contains(got.Why, "no CI sign-in store") {
		t.Fatalf("features off: %s, want approval keys with the reason", featureNames(s.featuresOff()))
	}
	// With the store, they are on.
	s = &Server{CILogins: fakeCILogins{}}
	for _, f := range s.featuresOff() {
		if f.Name == "approval keys for reviewer runs" {
			t.Errorf("approval keys still off with a CI sign-in store: %v", f)
		}
	}
}

func TestLogOffFeatures(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	(&Server{}).LogOffFeatures(slog.New(slog.NewTextHandler(&buf, nil)))
	out := buf.String()
	if !strings.Contains(out, "approval keys for reviewer runs are off: the launcher store has no CI sign-in store") ||
		!strings.Contains(out, "agent keys are off") {
		t.Errorf("log:\n%s", out)
	}
	if n := strings.Count(out, "level=WARN"); n != len((&Server{}).featuresOff()) {
		t.Errorf("%d warnings, want one per feature:\n%s", n, out)
	}
}

// On a hosted server, /readyz fails with the reason while a feature it
// needs is off; a server that isn't hosted is not held back.
func TestReadyzHostedFeatures(t *testing.T) {
	t.Parallel()
	s := &Server{Hosted: true}
	w := httptest.NewRecorder()
	s.readyz(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "approval keys for reviewer runs: the launcher store has no CI sign-in store") {
		t.Errorf("hosted with features off: %d %q", w.Code, w.Body.String())
	}
	s = &Server{}
	w = httptest.NewRecorder()
	s.readyz(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusOK {
		t.Errorf("not hosted: %d %q", w.Code, w.Body.String())
	}
}

// Asking which features are off while the first CI sign-in builds its
// checker must not race (run with -race).
func TestFeaturesOffWithCIDeps(t *testing.T) {
	t.Parallel()
	s := &Server{Hosted: true}
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() { defer wg.Done(); s.ciDeps() }()
		go func() {
			defer wg.Done()
			s.readyz(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/readyz", nil))
		}()
	}
	wg.Wait()
}

func ciFeature(s *Server) (Feature, bool) {
	for _, f := range s.featuresOff() {
		if f.Name == "CI sign-in" {
			return f, true
		}
	}
	return Feature{}, false
}

// Without MERGEPACE_TOKEN_KEY, CI sign-in is off even when the App, the
// public URL and the checker are all there, and the list says so.
func TestFeaturesOffCISignInNeedsTokenKey(t *testing.T) {
	t.Parallel()
	s := &Server{CIJobs: &fakeCIJobs{}, CILogins: fakeCILogins{}}
	f, off := ciFeature(s)
	if !off || !strings.Contains(f.Why, "MERGEPACE_TOKEN_KEY") || !strings.Contains(f.Why, "restart the server") || !f.NeededHosted {
		t.Fatalf("CI sign-in with no token key: %v (off %v)", f, off)
	}
	s.Tokens, _ = agenttoken.NewSigner("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if f, off := ciFeature(s); off {
		t.Errorf("CI sign-in still off with the token key: %v", f)
	}
	// A hosted server's /readyz lists it when only the key is missing.
	h := &Server{Hosted: true, CIJobs: &fakeCIJobs{}, CILogins: fakeCILogins{}}
	w := httptest.NewRecorder()
	h.readyz(w, httptest.NewRequest(http.MethodGet, "/readyz", nil))
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), "CI sign-in: MERGEPACE_TOKEN_KEY isn't set") {
		t.Errorf("readyz: %d %q", w.Code, w.Body.String())
	}
}

// With the App and the public URL set but no code host connection, the
// reason names the connection, not an issuer.
func TestCIJobsWhyNoCodeHostConnection(t *testing.T) {
	t.Parallel()
	s := &Server{App: ghapp.New(1, testAppKey(t), "http://127.0.0.1:1"), PublicURL: "https://mergepace.example"}
	why := s.ciJobsWhy()
	if !strings.Contains(why, "code host connection") || !strings.Contains(why, "restart the server") || strings.Contains(why, "issuer") {
		t.Errorf("why: %q", why)
	}
	s.GitHub = &github.Client{BaseURL: "http://127.0.0.1:1"}
	if why := s.ciJobsWhy(); strings.Contains(why, "connection") {
		t.Errorf("with a connection, why: %q", why)
	}
}

// The start-up log reads right for a singular and a plural name.
func TestFeatureSentence(t *testing.T) {
	t.Parallel()
	if got := (Feature{Name: "CI sign-in", Singular: true, Why: "x"}).Sentence(); got != "CI sign-in is off: x" {
		t.Errorf("singular: %q", got)
	}
	if got := (Feature{Name: "agent keys", Why: "x"}).Sentence(); got != "agent keys are off: x" {
		t.Errorf("plural: %q", got)
	}
	var buf bytes.Buffer
	(&Server{}).LogOffFeatures(slog.New(slog.NewTextHandler(&buf, nil)))
	if out := buf.String(); !strings.Contains(out, "CI sign-in is off: ") || strings.Contains(out, "CI sign-in are off") {
		t.Errorf("log:\n%s", out)
	}
}

package githubtest

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/integration"
)

func TestNewServerIsTLSAndTrusted(t *testing.T) {
	t.Parallel()
	srv := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "pong")
	}))
	if !strings.HasPrefix(srv.URL, "https://") {
		t.Fatalf("URL = %q, want https://", srv.URL)
	}
	resp, err := HTTP(srv).Get(srv.URL)
	if err != nil {
		t.Fatalf("GET through HTTP(srv): %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "pong" {
		t.Fatalf("body = %q, want pong", body)
	}
}

func TestHTTPRefusesPlainClientTrust(t *testing.T) {
	t.Parallel()
	srv := NewServer(t, http.NotFoundHandler())
	// A client with the default trust store must not trust the fake's
	// certificate: HTTP is the only way in.
	if _, err := http.DefaultClient.Get(srv.URL); err == nil {
		t.Fatal("default client trusted the test certificate")
	}
}

func TestRoutesAnswerKnownPathsOnly(t *testing.T) {
	t.Parallel()
	srv := NewServer(t, Routes{"/repos/acme/app": `{"default_branch":"main"}`})
	for path, want := range map[string]int{"/repos/acme/app": 200, "/repos/acme/other": 404} {
		resp, err := HTTP(srv).Get(srv.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("%s answered %d, want %d", path, resp.StatusCode, want)
		}
	}
}

func TestAppHostNamesTheAppOnlyWithASlug(t *testing.T) {
	t.Parallel()
	for slug, want := range map[string]int{"mergepace-x": 200, "": 404} {
		srv := AppHost(t, slug)
		resp, err := srv.Client().Get(srv.URL + "/app")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("slug %q: /app answered %d, want %d", slug, resp.StatusCode, want)
		}
	}
}

func TestProxyForwardsToTrustedServer(t *testing.T) {
	t.Parallel()
	back := NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "from "+r.URL.Path)
	}))
	front := NewServer(t, Proxy(back))
	resp, err := HTTP(front).Get(front.URL + "/x")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if string(body) != "from /x" {
		t.Fatalf("body = %q, want %q", body, "from /x")
	}
}

// Attempts follows the integrations base's retries.
func TestAttemptsFollowsTheBase(t *testing.T) {
	t.Parallel()
	if Attempts != integration.DefaultRetries+1 {
		t.Fatalf("Attempts = %d, want %d", Attempts, integration.DefaultRetries+1)
	}
}

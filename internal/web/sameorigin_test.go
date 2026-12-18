package web

import (
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"
)

// Every page form that changes something (a POST route behind s.ui,
// s.settingsUI or s.sameOrigin) refuses a request sent from another site
// (#2933). The forms carry no token: the sign-in cookie is SameSite=Lax
// and sameOrigin refuses a foreign Origin, or a cross-site request that
// sends none. The routes are read from server.go, so a new one is
// checked without being listed here.
func TestEveryPagePostRefusesOtherSites(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("server.go")
	if err != nil {
		t.Fatal(err)
	}
	line := regexp.MustCompile(`(?m)^\s*mux\.Handle\("POST ([^"]+)"(\+\w+)?,.*$`)
	var paths []string
	for _, m := range line.FindAllStringSubmatch(string(src), -1) {
		if !regexp.MustCompile(`s\.(ui|settingsUI|sameOrigin)\(`).MatchString(m[0]) {
			continue // keys, signatures or the webhook secret guard these
		}
		p := m[1]
		if m[2] == "+signOutEverywherePath" {
			p += signOutEverywherePath
		}
		paths = append(paths, p)
	}
	if len(paths) < 20 {
		t.Fatalf("found only %d page POST routes in server.go: %v; the test's pattern is out of date", len(paths), paths)
	}
	fill := strings.NewReplacer("{owner}", "acme", "{name}", "app", "{action}", "x", "{id}", "1")

	site, _ := signinServer(t)
	c, _ := signIn(t, site, "good")
	const refused = "This form was sent from another site."
	for _, p := range paths {
		u := site.URL + fill.Replace(p)
		for name, headers := range map[string]map[string]string{
			"foreign Origin":                   {"Origin": "https://evil.example"},
			"no Origin, cross-site fetch":      {"Sec-Fetch-Site": "cross-site"},
			"foreign Origin, same-site cookie": {"Origin": "https://evil.example", "Sec-Fetch-Site": "same-site"},
		} {
			req, _ := http.NewRequest(http.MethodPost, u, strings.NewReader(""))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			for k, v := range headers {
				req.Header.Set(k, v)
			}
			resp, err := c.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			body, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusForbidden || !strings.Contains(string(body), refused) {
				t.Errorf("POST %s with %s: %d %q, want 403 %q", p, name, resp.StatusCode, body, refused)
			}
		}
	}
}

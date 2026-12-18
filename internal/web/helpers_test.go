package web

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// Test helpers shared by several test files.

// forgetPerms drops the server's kept access answers, so the next request
// asks the code host again.
func forgetPerms(app *Server) {
	app.permMu.Lock()
	app.perms = nil
	app.permMu.Unlock()
}

// holdForRefusals makes the server hold the person for too many refused
// changes, as refusedLimit fresh refusals just now would, and forgets the
// kept answers so the next change is checked fresh. It returns the time
// the refusals were made at, so a test can expect the message they give.
func holdForRefusals(s *Server, login string, id int64) time.Time {
	now := s.Now()
	times := make([]time.Time, refusedLimit)
	for i := range times {
		times[i] = now
	}
	s.permMu.Lock()
	s.perms = permsFrom(map[string]permEntry{refusedKey(login, id): {refused: times}})
	s.permMu.Unlock()
	return now
}

// postPage sends a form from the pages (same origin) and returns the
// status and body, without following a redirect.
func postPage(t *testing.T, c *http.Client, site, path string, v url.Values) (int, string) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, site+path, strings.NewReader(v.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", site)
	cc := *c
	cc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := cc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

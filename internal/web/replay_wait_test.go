package web

import (
	"net/http"
	"strings"
	"testing"
)

// replayReport waits, without a clock, until the replay's status page has
// nothing left to refresh or load (the changed files come after the rest of
// the report, #1430), and returns that page's body.
func replayReport(t *testing.T, c *http.Client, statusURL string) string {
	t.Helper()
	var body string
	waitUntil(t, "the replay report to finish", func() bool {
		_, body = get(t, c, statusURL)
		return !strings.Contains(body, "hx-trigger") && !strings.Contains(body, "Loading")
	})
	return body
}

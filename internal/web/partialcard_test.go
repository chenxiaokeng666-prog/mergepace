package web

import (
	"net/http"
	"strings"
)

// isPartialAnswer reports whether a page-less answer to a form press is
// what the htmx forms expect: 200, not cached, no <html> page, and a body
// that starts with prefix (the element it swaps in).
func isPartialAnswer(resp *http.Response, body, prefix string) bool {
	return resp.StatusCode == http.StatusOK && resp.Header.Get("Cache-Control") == "no-store" &&
		!strings.Contains(body, "<html") && strings.HasPrefix(strings.TrimSpace(body), prefix)
}

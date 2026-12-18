package web

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// security.txt's Expires date follows the server's clock (#5484).
func TestSecurityTxtUsesServerClock(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	s := &Server{Now: func() time.Time { return now }}
	mux := http.NewServeMux()
	s.siteFileRoutes(mux)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest("GET", "/.well-known/security.txt", nil))
	want := "Expires: " + now.Add(securityTxtLife).Format(time.RFC3339) + "\n"
	if !strings.Contains(rec.Body.String(), want) {
		t.Fatalf("got %q, want it to contain %q", rec.Body.String(), want)
	}
}

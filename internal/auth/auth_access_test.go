package auth

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// ssoSessions is a session store whose GitHub is gh's fake API and whose
// configured GitHub host is github.example (https).
func ssoSessions(t *testing.T, gh *httptest.Server) (*Sessions, *http.Request) {
	t.Helper()
	s, err := New(Config{ClientID: "c", ClientSecret: "s", PublicURL: "http://localhost:8080",
		GitHubURL: "https://github.example", APIURL: gh.URL, HTTP: gh.Client()})
	if err != nil {
		t.Fatal(err)
	}
	s.randN = func(int64) int64 { return 0 } // retry times exact; TestLeftOutRetriesSpread checks the jitter
	s.sessions[testSID] = &session{user: User{ID: 1}, token: "t", expires: time.Now().Add(time.Hour)}
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.AddCookie(&http.Cookie{Name: "mp_session", Value: testSID})
	return s, r
}

// orgServer answers /organizations/1 with whatever answer holds.
func orgServer(t *testing.T, answer *func(w http.ResponseWriter)) (*Sessions, *session, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/organizations/1" {
			t.Errorf("unexpected request %s", r.URL.Path)
			return
		}
		calls.Add(1)
		(*answer)(w)
	}))
	t.Cleanup(gh.Close)
	s, _ := ssoSessions(t, gh)
	return s, s.sessions[testSID], &calls
}

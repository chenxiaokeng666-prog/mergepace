package oauth

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

// #2102: a code whose browser session ended before the app collected it
// is refused, saying to connect again.
func TestSessionEndedRefusesTheCode(t *testing.T) {
	t.Parallel()
	s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
	db := &endedSession{memBackend: newMemBackend()}
	s.UseDatabase(func() Backend { return db }, plainSealer{})
	f := newCodeFlow(t, s, time.Now())
	if w := f.exchange(); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid_grant") || !strings.Contains(w.Body.String(), "connect it again") {
		t.Fatalf("a code whose session ended: %d %s, want invalid_grant saying to connect again", w.Code, w.Body)
	}
}

type endedSession struct{ *memBackend }

func (endedSession) SpendCode(context.Context, string, time.Time, string, Grant, time.Time, int, int) error {
	return ErrSessionEnded
}

// #2102: without a database, a code allowed in a browser session that
// then signed out is refused too (SessionLive), saying to connect again;
// with no way to ask, it is refused (fail closed); a live session's code
// works.
func TestSessionEndedWithoutDatabase(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		live func(string) bool
		ok   bool
	}{
		"signed out": {live: func(h string) bool { return h != "browser-hash" }},
		"no check":   {},
		"signed in":  {live: func(h string) bool { return h == "browser-hash" }, ok: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := New("https://m.example", []byte("0123456789abcdef0123456789abcdef"))
			s.Check = func(*http.Request) (*User, Refusal) {
				return &User{Login: "octo", ID: 1, Session: "browser-hash"}, RefusalEnded
			}
			s.SessionLive = tc.live
			client, _ := s.seal(sealed{Kind: "client", ID: randomID(), URIs: []string{"https://app.example/cb"}})
			v := strings.Repeat("v", 43)
			code, w := allowAs(t, s, client, v)
			if code == "" {
				t.Fatalf("Allow: %d %s", w.Code, w.Body)
			}
			out := codeFlow{s: s, client: client, code: code, verifier: v}.exchange()
			if tc.ok {
				if out.Code != http.StatusOK {
					t.Fatalf("exchange: %d %s, want tokens", out.Code, out.Body)
				}
				return
			}
			if out.Code != http.StatusBadRequest || !strings.Contains(out.Body.String(), "invalid_grant") || !strings.Contains(out.Body.String(), "connect it again") {
				t.Fatalf("exchange: %d %s, want invalid_grant saying to connect again", out.Code, out.Body)
			}
		})
	}
}

// #2811: the message fits both ways a browser's session ends: signing out
// and pressing Sign in again.
func TestErrSessionEndedWording(t *testing.T) {
	t.Parallel()
	if got, want := ErrSessionEnded.Error(), "your Mergepace sign-in in that browser ended after you allowed this app; connect it again"; got != want {
		t.Errorf("ErrSessionEnded = %q, want %q", got, want)
	}
}

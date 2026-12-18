package auth

import (
	"net/http"
	"net/url"

	"github.com/mergepace/mergepace/internal/oauth"
)

// ForConnector makes o, the MCP connector's authorization server, use
// these sessions: who is signed in and, for Allow on the consent page,
// why not (one hook, Check), and where signing in starts. cmd/mergepace and the web tests
// use it, so the tests check the server's own wiring (#2140).
func (s *Sessions) ForConnector(o *oauth.Server) {
	o.Check = s.connectorCheck
	o.SessionLive = s.sessionLive
	o.LoginURL = func(next string) string { return "/login?next=" + url.QueryEscape(next) }
	// "Sign in again" starts GitHub sign-in straight away: the Sign in
	// page would show the person as signed in already.
	o.SignInURL = func(next string) string { return "/login/github?next=" + url.QueryEscape(next) }
}

// connectorCheck is Check for the authorization server.
func (s *Sessions) connectorCheck(r *http.Request) (*oauth.User, oauth.Refusal) {
	u, why := s.Check(r)
	if u != nil {
		// The account by its ID, and the browser session by its hash
		// (the one Check found: its cookie is a valid ID), so the sign-in
		// joins the account without a lookup by code host identity and
		// is refused once this session ends before the app collects it
		// (#2102).
		ou := &oauth.User{Login: u.Login, ID: u.ID, AccountID: u.AccountID}
		if c, err := r.Cookie(s.sessionName()); err == nil && ValidID(c.Value) {
			ou.Session = hashID(c.Value)
		}
		return ou, oauth.RefusalEnded
	}
	return nil, connectorRefusal(why)
}

// connectorRefusal is why, for the authorization server. A reason it
// doesn't know counts as ended (fail closed): Allow then says to start
// connecting again, and lets nothing through.
func connectorRefusal(why Refusal) oauth.Refusal {
	switch why {
	case RefusedUnsaved:
		return oauth.RefusalSignInAgain
	case RefusedOutage:
		return oauth.RefusalOutage
	}
	return oauth.RefusalEnded
}

// sessionLive reports whether a session with this hash (hashID) is signed
// in on this copy now: the authorization server asks it, without a
// database, before it collects a code allowed in that session (#2102).
// It looks through this copy's sessions (at most maxSessions).
func (s *Sessions) sessionLive(hash string) bool {
	if hash == "" {
		return false
	}
	now := s.cfg.Now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, sess := range s.sessions {
		if hashID(id) != hash {
			continue
		}
		return !now.After(sess.expires) && (sess.idleUntil.IsZero() || !now.After(sess.idleUntil))
	}
	return false
}

package web

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// serverAdmin says whether the person behind r runs this server, so a page
// may show them server settings (MERGEPACE_TOKEN_KEY, DATABASE_URL, …), API
// paths, MCP tool names and links to the GitHub App owner's pages. Everyone
// else reads "Ask whoever runs this server to …" (docs/design/ui, "No
// server settings on a user's screen"). Hiding text loosens nothing, so
// when in doubt it says no:
//   - on the hosted server (Hosted), only the signed-in logins in
//     ServerAdmins, never the App owner; nobody when it isn't set (#1907);
//   - without sign-in with GitHub, everyone (the person at the screen runs
//     the server, or has its password);
//   - with sign-in, the logins in ServerAdmins when it is set; otherwise
//     the GitHub App's owner when that owner is a person; otherwise nobody.
//
// It also opens the server admin page (/admin, adminpage.go).
func (s *Server) serverAdmin(r *http.Request) bool {
	if s.Hosted {
		if s.Auth == nil {
			return false
		}
		login, _ := s.userID(r)
		return s.listedAdmin(login)
	}
	if s.Auth == nil {
		return true
	}
	login, id := s.userID(r)
	if login == "" {
		return false
	}
	if len(s.ServerAdmins) > 0 {
		return s.listedAdmin(login)
	}
	if s.App == nil {
		return false
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	slug := s.App.Slug(ctx)
	if slug == "" {
		return false
	}
	o, err := s.Auth.AppOwner(ctx, r, slug)
	return err == nil && o.Person && o.ID == id
}

// listedAdmin says whether login is in ServerAdmins (any case); never for
// no login.
func (s *Server) listedAdmin(login string) bool {
	if login == "" {
		return false
	}
	for _, a := range s.ServerAdmins {
		if strings.EqualFold(a, login) {
			return true
		}
	}
	return false
}

// ParseServerAdmins reads MERGEPACE_SERVER_ADMINS: GitHub logins separated
// by commas (spaces and empty items ignored, a leading @ dropped).
func ParseServerAdmins(v string) []string {
	var out []string
	for _, a := range strings.Split(v, ",") {
		a = strings.TrimPrefix(strings.TrimSpace(a), "@")
		if a != "" {
			out = append(out, a)
		}
	}
	return out
}

// keysOffText says this server makes no access keys: with the setting for
// whoever runs it, in plain words for everyone else.
func (s *Server) keysOffText(r *http.Request) string {
	if s.serverAdmin(r) {
		return "This server doesn't make access keys: set MERGEPACE_TOKEN_KEY and restart it."
	}
	return "This server doesn't make access keys yet. Ask whoever runs it to turn them on."
}

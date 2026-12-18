package web

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
)

// supportEnv is the optional address for "Report a problem".
const supportEnv = "MERGEPACE_SUPPORT_URL"

// checkSupportURL says whether v can be the support address: empty (the link
// is left out), an https:// page or a mailto: address.
func checkSupportURL(v string) error {
	if v == "" {
		return nil
	}
	l := strings.ToLower(v)
	if (strings.HasPrefix(l, "https://") && len(v) > len("https://")) || (strings.HasPrefix(l, "mailto:") && len(v) > len("mailto:")) {
		return nil
	}
	return errors.New(supportEnv + " must start with https:// or mailto:. Set it to your support page or address, or unset it to leave the link out.")
}

// reportURL is the "Report a problem" link for the page at path: the https
// address as it is, or, for a mailto: address, the /support page (supportPage)
// that shows the address to copy. "" when no address is set.
func (s *Server) reportURL(path string) string {
	v := strings.TrimSpace(s.SupportURL)
	switch {
	case v == "":
		return ""
	case !strings.HasPrefix(strings.ToLower(v), "mailto:"):
		return v
	}
	return "/support?from=" + url.QueryEscape(cleanFrom(path))
}

// cleanFrom is the page path a report is about: it must be a path on this
// server (starts with one "/"), has no query string and is at most 200
// characters; anything else is "/".
func cleanFrom(p string) string {
	p, _, _ = strings.Cut(p, "?")
	if !strings.HasPrefix(p, "/") || strings.HasPrefix(p, "//") || strings.ContainsAny(p, "\r\n\\") {
		return "/"
	}
	if len(p) > 200 {
		p = p[:200]
	}
	return p
}

// supportView is what the /support page shows.
type supportView struct {
	// Address is the email address to copy; Open is the mailto: link with a
	// subject and body that hold the page path and the server's commit only
	// (no query string, no names, no settings, no tokens).
	Address, Open string
	// Hosted is true on the hosted service, where the Mergepace team
	// answers, not whoever runs the server.
	Hosted bool
}

// supportPage is GET /support: the address for "Report a problem" with a
// Copy button and an "Open in your email app" link, for people with no
// mail app set up. Without a mailto: address there is no page.
func (s *Server) supportPage(w http.ResponseWriter, r *http.Request) {
	v := strings.TrimSpace(s.SupportURL)
	if !strings.HasPrefix(strings.ToLower(v), "mailto:") {
		s.notFound(w, r)
		return
	}
	from := cleanFrom(r.URL.Query().Get("from"))
	to, _, _ := strings.Cut(v, "?")
	q := url.Values{}
	q.Set("subject", "Mergepace: problem on "+from)
	q.Set("body", "Page: "+from+"\nMergepace version: "+s.commit()+"\n\nWhat happened:\n")
	d := s.openPageData(r)
	d.Title = "Report a problem"
	d.Support = &supportView{
		Address: to[len("mailto:"):],
		Open:    to + "?" + strings.ReplaceAll(q.Encode(), "+", "%20"),
		Hosted:  s.Hosted,
	}
	s.render(w, "support", "layout.html", d)
}

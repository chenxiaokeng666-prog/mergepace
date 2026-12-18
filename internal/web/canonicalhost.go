package web

// One public address (#2918): a server reached on more than one address (a
// hosting service's own address next to the one people use) would split
// sign-ins between them, and the second address can be indexed or used to
// make a real-looking phishing link. With MERGEPACE_PUBLIC_URL set, a page
// asked for on any other address goes to the same path there.

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// publicOrigin is the scheme, host and path of public (Server.PublicURL),
// with the host in lower case and without its scheme's default port. ok is
// false when it isn't an http or https address with a host: nothing is
// redirected then.
func publicOrigin(public string) (u *url.URL, ok bool) {
	u, err := url.Parse(strings.TrimSpace(public))
	if err != nil || u.Host == "" || u.User != nil {
		return nil, false
	}
	u.Scheme = strings.ToLower(u.Scheme)
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, false
	}
	u.Host = hostKey(u.Host, u.Scheme)
	u.Path = strings.TrimRight(u.Path, "/")
	u.RawPath, u.RawQuery, u.Fragment = "", "", ""
	return u, true
}

// hostKey is host as compared with the public address's: in lower case,
// without scheme's default port (:443 for https, :80 for http).
func hostKey(host, scheme string) string {
	host = strings.ToLower(strings.TrimSpace(host))
	def := ":443"
	if scheme == "http" {
		def = ":80"
	}
	return strings.TrimSuffix(host, def)
}

// internalHost says whether host (a request's Host, with or without a
// port) can only be reached from inside: this machine (localhost, a
// loopback address), a private or link-local address, or a name without a
// dot (a container's or a machine's name on the local network). Local
// probes and the CLI on the same machine use those, and so does a proxy
// in front of Mergepace that passes its own address for the server's: such
// a request is served, never redirected (a redirect would come back the
// same way, for ever). None of them can be indexed or put in a link
// people trust.
func internalHost(host string) bool {
	name := host
	if h, _, err := net.SplitHostPort(host); err == nil {
		name = h
	}
	name = strings.TrimSuffix(strings.TrimPrefix(name, "["), "]")
	if ip, err := netip.ParseAddr(name); err == nil {
		return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
	}
	return strings.EqualFold(name, "localhost") || !strings.Contains(strings.TrimSuffix(name, "."), ".")
}

// canonicalHost sends GET and HEAD requests on any address but the public
// one (Server.PublicURL) to the same path and query there, with a 308.
// Left as they are: other methods (GitHub's webhooks don't follow
// redirects, and agents may call the API and MCP on another address,
// MERGEPACE_URL), the health addresses (healthPath), requests on an
// address only reachable from inside (internalHost) and requests without a
// Host. Without a usable public address nothing changes.
func (s *Server) canonicalHost(next http.Handler) http.Handler {
	pub, ok := publicOrigin(s.PublicURL)
	if !ok {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (r.Method != http.MethodGet && r.Method != http.MethodHead) || healthPath(r) || r.Host == "" ||
			hostKey(r.Host, pub.Scheme) == pub.Host || internalHost(r.Host) {
			next.ServeHTTP(w, r)
			return
		}
		http.Redirect(w, r, pub.Scheme+"://"+pub.Host+pub.Path+r.URL.RequestURI(), http.StatusPermanentRedirect)
	})
}

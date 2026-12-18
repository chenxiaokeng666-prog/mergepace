package safehttp

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// Outbound is what the server's operator allows beyond public addresses,
// for a server on a private network (trust design, section 9): private
// addresses Mergepace may call, and a proxy every call goes through. It is
// server-only: only the server's own file sets it (config's outbound), and
// it is never a level setting. The zero value allows nothing more and uses
// no proxy, as before.
//
// Even with an allow list and a proxy, a call is still https:// only,
// follows no redirects and looks a name up once: Mergepace checks every
// address before it connects, and through a proxy it asks for the checked
// address, never the name, so the proxy can't be pointed elsewhere by a
// second lookup.
type Outbound struct {
	prefixes []netip.Prefix
	hosts    []string // lower case, without a trailing dot
	shown    []string // the allow list as Mergepace reads it, for Setup
	proxy    *url.URL
}

// MaxAllow is the most entries outbound.allow may have.
const MaxAllow = 100

// hostName is one DNS name: labels of letters, digits and "-", without a
// "-" at either end of a label.
var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)*[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// ParseOutbound reads outbound.allow and outbound.proxy. Each allow entry is
// a range (10.0.0.0/8, fd00::/8), one address (10.1.2.3), or a host name
// (tracker.corp.example: whatever it resolves to, except link-local and
// cloud metadata addresses, which only a range or address allows). The proxy is an http://
// or https:// address with a host and nothing after it but a port. Errors
// say which entry is wrong and what to write instead; they never contain
// the proxy's user name or password.
func ParseOutbound(allow []string, proxy string) (Outbound, error) {
	var o Outbound
	if len(allow) > MaxAllow {
		return o, fmt.Errorf("outbound.allow has %d entries: give at most %d (use ranges such as 10.0.0.0/8 to cover many addresses)", len(allow), MaxAllow)
	}
	seen := map[string]bool{}
	for _, raw := range allow {
		e := strings.TrimSpace(raw)
		if e == "" {
			return o, errors.New("outbound.allow has an empty entry: give a range (10.0.0.0/8), an address (10.1.2.3) or a host name, or remove it")
		}
		var key string
		switch {
		case strings.Contains(e, "/"):
			p, err := netip.ParsePrefix(e)
			if err != nil {
				return o, fmt.Errorf("outbound.allow: %q isn't a range: write it like 10.0.0.0/8 or fd00::/8", e)
			}
			if err := checkPrefix(e, p); err != nil {
				return o, err
			}
			o.prefixes = append(o.prefixes, p)
			key = p.String()
			if p.IsSingleIP() {
				key = p.Addr().String()
			}
		default:
			if a, err := netip.ParseAddr(strings.Trim(e, "[]")); err == nil {
				if a.Zone() != "" {
					return o, fmt.Errorf("outbound.allow: %q has a zone (%%%s): write the address without it", e, a.Zone())
				}
				p := netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen())
				o.prefixes = append(o.prefixes, p)
				key = a.Unmap().String()
				break
			}
			h := strings.TrimSuffix(strings.ToLower(e), ".")
			if strings.Contains(h, "*") {
				return o, fmt.Errorf("outbound.allow: %q has a *: list each host name in full, or give its addresses as a range", e)
			}
			if len(h) > 253 || !hostName.MatchString(h) {
				return o, fmt.Errorf("outbound.allow: %q isn't a range, an address or a host name: write it like 10.0.0.0/8, 10.1.2.3 or tracker.example.com", e)
			}
			o.hosts = append(o.hosts, h)
			key = h
		}
		if seen[key] {
			return o, fmt.Errorf("outbound.allow lists %s twice: keep one", key)
		}
		seen[key] = true
		o.shown = append(o.shown, key)
	}
	if p := strings.TrimSpace(proxy); p != "" {
		u, err := parseProxy(p)
		if err != nil {
			return Outbound{}, err
		}
		o.proxy = u
	}
	return o, nil
}

// checkPrefix refuses a range that isn't written from its start (it would
// cover more than it seems to), IPv4 written inside IPv6, and a range that
// covers every address.
func checkPrefix(e string, p netip.Prefix) error {
	if p.Addr().Is4In6() {
		return fmt.Errorf("outbound.allow: %q is an IPv4 range written as IPv6: write it as IPv4, like 10.0.0.0/8", e)
	}
	if p.Bits() == 0 {
		return fmt.Errorf("outbound.allow: %q allows every address: list only the private ranges Mergepace should reach", e)
	}
	if m := p.Masked(); m != p {
		return fmt.Errorf("outbound.allow: %q doesn't start where its range starts: write %s", e, m)
	}
	return nil
}

// parseProxy reads outbound.proxy. Its errors never show the user name or
// password.
func parseProxy(p string) (*url.URL, error) {
	u, err := url.Parse(p)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.Opaque != "" {
		return nil, errors.New("outbound.proxy must be an address like http://proxy.example:3128 (http:// or https://, then the proxy's host)")
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return nil, fmt.Errorf("outbound.proxy must be only the proxy's address, like %s://%s: take off the part after the host", u.Scheme, u.Host)
	}
	if port := u.Port(); port != "" {
		var n int
		if _, err := fmt.Sscan(port, &n); err != nil || n < 1 || n > 65535 {
			return nil, errors.New("outbound.proxy's port must be a number from 1 to 65535")
		}
	}
	return &url.URL{Scheme: u.Scheme, User: u.User, Host: u.Host}, nil
}

// Empty reports whether o allows nothing more than the default and uses no
// proxy.
func (o Outbound) Empty() bool { return len(o.shown) == 0 && o.proxy == nil }

// AllowList is the allow list as Mergepace reads it (ranges, addresses and
// host names), in the file's order, for the server's Setup.
func (o Outbound) AllowList() []string { return append([]string(nil), o.shown...) }

// Proxy is the proxy's address without its user name or password, or ""
// when there is none.
func (o Outbound) Proxy() string {
	if o.proxy == nil {
		return ""
	}
	return o.proxy.Scheme + "://" + o.proxy.Host
}

// nameNeverReaches are the addresses a host name in outbound.allow never
// reaches, whatever the name resolves to (#2746): link-local addresses and
// cloud metadata addresses. A name's DNS answer can change, and these
// addresses hand out the server's own cloud credentials. Only a range or
// address entry that covers one allows it: the operator listed it on
// purpose.
var nameNeverReaches = []netip.Prefix{
	netip.MustParsePrefix("169.254.0.0/16"),    // IPv4 link-local, and the cloud metadata address 169.254.169.254
	netip.MustParsePrefix("fe80::/10"),         // IPv6 link-local
	netip.MustParsePrefix("fd00:ec2::254/128"), // the cloud metadata address over IPv6
}

// nameMayReach reports whether a host-name entry may reach a: a isn't
// link-local or a cloud metadata address (nameNeverReaches). IPv4 inside
// IPv6 is judged as the IPv4 address.
func nameMayReach(a netip.Addr) bool {
	a = a.Unmap().WithZone("")
	for _, p := range nameNeverReaches {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

// allows reports whether o lets a call to host (as the URL names it) reach
// a: a is in an allowed range, or host is an allowed name and a isn't an
// address a name never reaches (nameNeverReaches).
func (o *Outbound) allows(host string, a netip.Addr) bool {
	if o == nil {
		return false
	}
	a = a.Unmap()
	for _, p := range o.prefixes {
		if p.Contains(a) {
			return true
		}
	}
	return o.listsName(host) && nameMayReach(a)
}

// listsName reports whether host (as a URL names it) is a host name in o's
// allow list: any case, a trailing dot ignored.
func (o *Outbound) listsName(host string) bool {
	if o == nil {
		return false
	}
	h := strings.TrimSuffix(strings.ToLower(host), ".")
	if h == "" {
		return false
	}
	for _, n := range o.hosts {
		if n == h {
			return true
		}
	}
	return false
}

// server is the operator's Outbound for every Client that sets none.
var server atomic.Pointer[Outbound]

// SetOutbound sets what the server's operator allows (from the server's own
// file), for every Client whose Outbound is nil. The server calls it once
// at start, before any call; the zero Outbound puts the default back.
func SetOutbound(o Outbound) { server.Store(&o) }

// ServerOutbound is what SetOutbound last set: the zero Outbound until then.
func ServerOutbound() Outbound {
	if o := server.Load(); o != nil {
		return *o
	}
	return Outbound{}
}

// Allowed reports whether a call to host (as a URL names it) may reach a
// under the server's rules: a is public, or the operator allows it
// (SetOutbound). A form that checks an address people type in before
// saving it uses this, so it agrees with the calls.
func Allowed(host string, a netip.Addr) bool {
	return Public(a) || server.Load().allows(host, a)
}

// AllowedName reports whether the server's operator allows host by name
// (a host name listed in outbound.allow, matched as the calls match it:
// any case, a trailing dot ignored). A form that refuses a name such as
// localhost before saving uses this, so it agrees with the calls.
func AllowedName(host string) bool {
	return server.Load().listsName(host)
}

// errProxy is wrapped by the errors of connecting through the proxy.
var errProxy = errors.New("proxy")

// proxyError is the plain-words error of a proxy that couldn't be used. It
// never holds the proxy's user name or password.
type proxyError struct {
	msg string
	err error // the cause, if any
}

func (e *proxyError) Error() string { return e.msg }
func (e *proxyError) Unwrap() []error {
	if e.err == nil {
		return []error{errProxy}
	}
	return []error{errProxy, e.err}
}

// dialProxy connects to target (a checked address and port) through the
// proxy: it connects to the proxy, over TLS for an https:// proxy, and asks
// it for a tunnel (CONNECT) to target. Nothing of the request is sent
// before the tunnel is open, so a failure here never sends anything.
func dialProxy(ctx context.Context, proxy *url.URL, base *tls.Config, dial func(context.Context, string, string) (net.Conn, error), target string) (net.Conn, error) {
	port := proxy.Port()
	if port == "" {
		port = "80"
		if proxy.Scheme == "https" {
			port = "443"
		}
	}
	conn, err := dial(ctx, "tcp", net.JoinHostPort(proxy.Hostname(), port))
	if err != nil {
		return nil, &proxyError{msg: "Couldn't connect to the proxy.", err: err}
	}
	ok := false
	defer func() {
		if !ok {
			conn.Close()
		}
	}()
	if d, has := ctx.Deadline(); has {
		conn.SetDeadline(d)
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if proxy.Scheme == "https" {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if base != nil {
			cfg = base.Clone()
			if cfg.MinVersion < tls.VersionTLS12 {
				cfg.MinVersion = tls.VersionTLS12
			}
		}
		cfg.ServerName = proxy.Hostname()
		cfg.NextProtos = nil
		tc := tls.Client(conn, cfg)
		if err := tc.HandshakeContext(ctx); err != nil {
			return nil, &proxyError{msg: "Couldn't connect to the proxy over HTTPS.", err: err}
		}
		conn = tc
	}
	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n", target, target)
	if u := proxy.User; u != nil {
		pw, _ := u.Password()
		fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", base64.StdEncoding.EncodeToString([]byte(u.Username()+":"+pw)))
	}
	b.WriteString("\r\n")
	if _, err := conn.Write([]byte(b.String())); err != nil {
		return nil, &proxyError{msg: "The proxy closed the connection.", err: err}
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, &proxyError{msg: "The proxy gave no usable answer.", err: err}
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, &proxyError{msg: fmt.Sprintf("The proxy refused the connection (%d).", resp.StatusCode)}
	}
	if br.Buffered() > 0 {
		return nil, &proxyError{msg: "The proxy sent more than its answer."}
	}
	conn.SetDeadline(time.Time{})
	ok = true
	return conn, nil
}

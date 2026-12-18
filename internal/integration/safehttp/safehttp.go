// Package safehttp makes the outgoing calls of integrations (launcher
// kinds, and every later one on the integrations base): requests to URLs
// that people type in, which must never reach a private network.
//
// A Client resolves the host once, refuses any address that isn't public
// (private, loopback, link-local, multicast, unspecified, carrier-grade NAT
// and the other special ranges below, in IPv4 and IPv6, including IPv4
// inside IPv6), and connects only to those checked addresses (the next
// one when one won't connect or doesn't answer in its share of the time),
// with the original host name for TLS. A second lookup is never made, so a
// name that changes its answer (DNS rebinding) can't move the connection.
// It follows no redirects (a 304 Not Modified is an answer, not a redirect),
// uses no proxy from the environment, and gives up after 10 seconds.
//
// On a private network the server's operator may allow some private
// addresses and name a proxy in the server's own file (Outbound,
// SetOutbound); every other rule above stays.
//
// A Client with ConfiguredHost set is for an address the server's operator
// or an admin configured (the git host's API, also a self-hosted one on a
// private network), never one a person typed into a form: it checks no
// address and uses the proxy from the environment, as http.DefaultTransport
// does. It is still https:// only, follows no redirects, keeps its time
// limit, and its errors hold no path or query. It keeps one transport for all
// its calls and reuses connections (a bounded idle pool); a Client without
// ConfiguredHost opens a new connection for every call.
//
// Design: docs/design/launch/README.md ("Security"); docs/integrations.md.
package safehttp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// DefaultTimeout is the total time a call may take, from the lookup to the
// end of the answer's body (until the caller closes it).
const DefaultTimeout = 10 * time.Second

// maxAttempt is the most time one address may take to connect while other
// addresses are still left to try.
const maxAttempt = 3 * time.Second

// The idle pool of a ConfiguredHost client's shared transport: bounded, so
// many calls to one host reuse connections without keeping many open.
const (
	maxIdleConns        = 20
	maxIdleConnsPerHost = 10
	idleConnTimeout     = 90 * time.Second
)

// ErrRedirect is the error for an answer that redirects (3xx). Redirects
// are never followed: the person should give the final address.
var ErrRedirect = errors.New("The URL redirects; give the final address.")

// ErrBlocked is wrapped by the error for a URL whose host is, or resolves
// to, an address that isn't public.
var ErrBlocked = errors.New("address not allowed")

// Resolver looks up a host's addresses. *net.Resolver is one.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Client makes calls to public HTTPS addresses only (any address, with
// ConfiguredHost, for a configured host). The zero value is
// ready to use and safe for concurrent use; set the fields before the
// first call.
type Client struct {
	// Timeout is the total time for a call; DefaultTimeout when 0.
	Timeout time.Duration
	// Resolver looks up host names; net.DefaultResolver when nil.
	Resolver Resolver
	// TLS is the TLS configuration to start from (for example extra root
	// certificates); nil uses the system's roots. The server name is always
	// the URL's host.
	TLS *tls.Config
	// AllowAddr is for tests only: an address it returns true for is
	// allowed even when it isn't public (the loopback address of an
	// httptest server). Production code never sets it.
	AllowAddr func(netip.Addr) bool
	// Outbound is what the operator allows beyond public addresses, and
	// the proxy; nil uses the server's (SetOutbound). A ConfiguredHost
	// client doesn't use it.
	Outbound *Outbound
	// ConfiguredHost is only for an address the server's operator or an
	// admin configured, such as the git host's API (the hosted one, or a
	// self-hosted server on a private network): no address is
	// checked, so it may reach a private one, and the proxy comes from the
	// environment (HTTPS_PROXY, NO_PROXY and the rest, read as
	// http.DefaultTransport reads them) instead of outbound.proxy. Every
	// other rule stays: https:// only, no redirects, the time limit, errors
	// without the URL's path or query.
	//
	// It is set in code only, for a configured host, and never from a
	// setting, a form, a payload or anything else a person or another
	// service sends. Launcher URLs, webhooks, tracker URLs and any other
	// address a person types in never use it.
	ConfiguredHost bool
	// Transport is for tests only, and only with ConfiguredHost: it makes
	// the round trip in place of the client's own transport (an httptest
	// server's, which trusts its certificate, or a test's wrapper around
	// one). Every other rule stays: https:// only, no redirects, the time
	// limit, errors without the URL's path or query. A Client without
	// ConfiguredHost refuses every call while it is set. Production code
	// never sets it.
	Transport http.RoundTripper

	// dial replaces the network dial in this package's tests (an address
	// that never answers); nil uses a net.Dialer.
	dial func(ctx context.Context, network, address string) (net.Conn, error)

	// shared is the one transport of a ConfiguredHost client, made on the
	// first call (see sharedTransport).
	sharedOnce sync.Once
	shared     *http.Transport
}

// Error is a call that got no usable answer. Its message is plain words
// and never contains the URL's path or query, which may hold secrets.
type Error struct {
	// Sent is true when the request may have been sent: net/http had
	// written it in full to the connection's buffer (possibly before the
	// last flush). The other side may have acted on it even though no
	// answer came. It errs on the safe side: a request that is Sent is
	// treated as possibly delivered, never as failed.
	Sent bool
	// Timeout is true when the call ran out of time.
	Timeout bool
	// Status and Location are set only for a redirect (errors.Is(err,
	// ErrRedirect)): the 3xx status and the Location header as the answer
	// gave it ("" when it gave none), so a caller for a configured host may
	// decide itself whether to follow it. Neither is ever in the message.
	Status   int
	Location string
	msg      string
	err      error
}

func (e *Error) Error() string { return e.msg }

// Unwrap returns the cause (ErrBlocked, ErrRedirect, a context error, or
// a network error). It is never net/http's *url.Error, which holds the full
// URL with its query.
func (e *Error) Unwrap() error { return e.err }

// Do sends req and returns the answer. The caller closes the body.
//
// It fails, before anything is sent, when the URL isn't https://, when
// the host can't be found, or when the host is or resolves to an address
// that isn't public (errors.Is(err, ErrBlocked); never with ConfiguredHost,
// which checks no address). A 3xx answer other than 304 Not Modified is
// closed and returned as an error that wraps ErrRedirect, with its Status
// and Location; it is never followed. Every error is an
// *Error; its Sent field says whether the request may have been sent.
//
// When the host has several addresses, each is tried in turn until one
// connects; once a connection is made, no other address is tried. While
// other addresses are left, one address gets an equal share of the time
// left, at most 3 seconds, so an address that never answers can't use up
// the whole time limit; the last one gets all the time left.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	if req.URL == nil || req.URL.Scheme != "https" || req.URL.Hostname() == "" {
		return nil, &Error{msg: "The URL must start with https:// and name a host."}
	}
	if req.URL.User != nil {
		return nil, &Error{msg: "The URL must not contain a user name or password."}
	}
	if c.Transport != nil && !c.ConfiguredHost {
		// Fail closed: a replaced transport would skip the address checks.
		return nil, &Error{msg: "This client's transport is replaced, which only a configured host's client may do; nothing was sent. This is a bug in Mergepace."}
	}
	timeout := c.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	ctx, cancel := context.WithTimeout(req.Context(), timeout)
	keep := false // true once the body owns cancel
	defer func() {
		if !keep {
			cancel()
		}
	}()

	host := req.URL.Hostname()
	var out *Outbound
	var addrs []netip.Addr
	if !c.ConfiguredHost {
		out = c.Outbound
		if out == nil {
			out = server.Load()
		}
		var err error
		addrs, err = c.resolve(ctx, host, out)
		if err != nil {
			return nil, err
		}
	}
	port := req.URL.Port()
	if port == "" {
		port = "443"
	}

	dial := c.dial
	if dial == nil {
		var dialer net.Dialer
		dial = dialer.DialContext
	}
	tlsConf := &tls.Config{MinVersion: tls.VersionTLS12}
	if c.TLS != nil {
		tlsConf = c.TLS.Clone()
		if tlsConf.MinVersion < tls.VersionTLS12 {
			tlsConf.MinVersion = tls.VersionTLS12
		}
	}
	if !c.ConfiguredHost {
		tlsConf.ServerName = host
	}
	// With ConfiguredHost, net/http names each TLS connection itself: the
	// URL's host, or an https:// proxy's own host for the connection to it.
	var proxy *url.URL
	if out != nil {
		proxy = out.proxy
	}
	tr := &http.Transport{
		Proxy: nil, // never a proxy from the environment
		DialContext: func(dctx context.Context, network, _ string) (net.Conn, error) {
			// Only the addresses checked above, never a new lookup. Nothing
			// is sent before a connection is made, so trying the next
			// address after a failed connect can't send twice. The shares
			// come from the call's own deadline: net/http may dial with a
			// context that doesn't carry it.
			callDeadline, _ := ctx.Deadline()
			var last error
			for i, a := range addrs {
				actx, cancel := attemptContext(dctx, callDeadline, len(addrs)-i)
				target := net.JoinHostPort(a.String(), port)
				var conn net.Conn
				var err error
				if proxy != nil {
					// The proxy is asked for the checked address,
					// never the name, so it can't look it up again.
					conn, err = dialProxy(actx, proxy, c.TLS, dial, target)
				} else {
					conn, err = dial(actx, network, target)
				}
				cancel() // a connection made doesn't depend on its dial context
				if err == nil {
					return conn, nil
				}
				last = err
				if dctx.Err() != nil || ctx.Err() != nil {
					break
				}
			}
			return nil, last
		},
		TLSClientConfig:        tlsConf,
		TLSHandshakeTimeout:    timeout,
		ResponseHeaderTimeout:  timeout,
		DisableKeepAlives:      true,
		MaxResponseHeaderBytes: 64 << 10,
	}
	var rt http.RoundTripper = tr
	switch {
	case c.Transport != nil:
		rt = c.Transport // tests only (see Transport)
	case c.ConfiguredHost:
		// A configured host: one transport for every call, so connections
		// are reused. net/http dials the address (or the environment's
		// proxy for it) itself, with no check.
		c.sharedOnce.Do(func() {
			tr.Proxy = http.ProxyFromEnvironment
			tr.DialContext = func(dctx context.Context, network, address string) (net.Conn, error) {
				return dial(dctx, network, address)
			}
			tr.DisableKeepAlives = false
			tr.MaxIdleConns = maxIdleConns
			tr.MaxIdleConnsPerHost = maxIdleConnsPerHost
			tr.IdleConnTimeout = idleConnTimeout
			c.shared = tr
		})
		rt = c.shared
	default:
		defer tr.CloseIdleConnections()
	}
	hc := &http.Client{
		Transport: rt,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	// Set from the transport's write goroutine; on some failure paths
	// net/http returns without waiting for it, so it must be atomic.
	var sent atomic.Bool
	trace := &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) { sent.Store(info.Err == nil) },
	}
	sendReq := req.Clone(httptrace.WithClientTrace(ctx, trace))
	resp, err := hc.Do(sendReq)
	if err != nil {
		return nil, c.callError(ctx, host, sent.Load(), err)
	}
	if resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.StatusCode != http.StatusNotModified {
		resp.Body.Close()
		return nil, &Error{Sent: true, Status: resp.StatusCode, Location: resp.Header.Get("Location"), msg: ErrRedirect.Error(), err: ErrRedirect}
	}
	// The body may still be read after Do returns: keep the time limit on
	// it by cancelling only when the caller closes it.
	resp.Body = &cancelBody{ReadCloser: resp.Body, cancel: cancel}
	keep = true
	return resp, nil
}

// attemptContext is the context for connecting to one address when left
// addresses (this one included) are still to try before the call's
// deadline: an equal share of the time left, at most maxAttempt, or all of
// it for the last address. Only connecting uses it.
func attemptContext(ctx context.Context, deadline time.Time, left int) (context.Context, context.CancelFunc) {
	if left <= 1 {
		return context.WithDeadline(ctx, deadline)
	}
	share := time.Until(deadline) / time.Duration(left)
	if share > maxAttempt {
		share = maxAttempt
	}
	return context.WithTimeout(ctx, share)
}

// cancelBody ends the call's context when the body is closed.
type cancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelBody) Close() error {
	err := b.ReadCloser.Close()
	b.cancel()
	return err
}

func (c *Client) callError(ctx context.Context, host string, sent bool, err error) error {
	timedOut := errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded)
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		timedOut = true
	}
	// Keep only the inner error: *url.Error holds the full URL and query.
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		err = urlErr.Err
	}
	e := &Error{Sent: sent, Timeout: timedOut, err: err}
	switch {
	case sent && timedOut:
		e.msg = "No answer in time after the request was sent; it may have been acted on."
	case sent:
		e.msg = "The connection closed after the request was sent, before an answer; it may have been acted on."
	case timedOut:
		e.msg = fmt.Sprintf("Couldn't reach %s in time; nothing was sent. Check that the address is right and online.", host)
	case errors.Is(err, context.Canceled):
		e.msg = "The call was cancelled before anything was sent."
	case errors.Is(err, errProxy):
		e.msg = fmt.Sprintf("Couldn't reach %s through the server's proxy; nothing was sent. Check that the address is right and online; if it is, ask whoever runs Mergepace to check the proxy (outbound.proxy in the server's file).", host)
	default:
		e.msg = fmt.Sprintf("Couldn't connect to %s; nothing was sent. Check that the address is right and online, and that it has a valid HTTPS certificate.", host)
	}
	return e
}

// resolve finds the addresses to connect to, in order: the host itself
// when it is an IP address, else the answers of a single lookup. Every
// answer must be public, so a name can't mix a public and a private
// address.
func (c *Client) resolve(ctx context.Context, host string, o *Outbound) ([]netip.Addr, error) {
	if a, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil {
		if !c.allowed(host, a, o) {
			return nil, blockedIP(a)
		}
		return []netip.Addr{a.Unmap()}, nil
	}
	r := c.Resolver
	if r == nil {
		r = net.DefaultResolver
	}
	addrs, err := r.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		e := &Error{msg: fmt.Sprintf("Couldn't find the host %s; nothing was sent. Check the address.", host), err: err}
		if ctx.Err() != nil {
			e.Timeout = true
			e.msg = fmt.Sprintf("Looking up the host %s took too long; nothing was sent. Try again later.", host)
		}
		return nil, e
	}
	out := make([]netip.Addr, 0, len(addrs))
	for _, a := range addrs {
		if !c.allowed(host, a, o) {
			if o.listsName(host) {
				return nil, blockedListedName(host)
			}
			return nil, blockedName(host)
		}
		out = append(out, a.Unmap())
	}
	return out, nil
}

func (c *Client) allowed(host string, a netip.Addr, o *Outbound) bool {
	if c.AllowAddr != nil && c.AllowAddr(a.Unmap()) {
		return true
	}
	return Public(a) || o.allows(host, a)
}

// blockedIP is the error for a URL whose host is itself an address that
// isn't public: the person typed it, so it is shown.
func blockedIP(a netip.Addr) error {
	return &Error{
		msg: fmt.Sprintf("The URL points to a private or local address (%s); give a public address.", a.Unmap()),
		err: ErrBlocked,
	}
}

// blockedName is the error for a host name that resolves to an address that
// isn't public. The address is never shown: on a shared server it would
// reveal the server's own internal DNS answers.
func blockedName(host string) error {
	return &Error{
		msg: fmt.Sprintf("The host %s points to a private or local address; give a public address.", host),
		err: ErrBlocked,
	}
}

// blockedListedName is the error for a host name listed in outbound.allow
// that resolves to an address a name never reaches (nameNeverReaches): it
// says what the operator lists to allow it. As in blockedName, the address
// is never shown.
func blockedListedName(host string) error {
	return &Error{
		msg: fmt.Sprintf("The host %s points to a private or local address; give a public address, or ask whoever runs this Mergepace server to list that address or its range in outbound.allow (a host name there never reaches link-local or cloud metadata addresses).", host),
		err: ErrBlocked,
	}
}

// globalUnicast6 is the only IPv6 space an integration may call (2000::/3);
// everything outside it (unrouted, IPv4 translation forms such as
// ::ffff:0:a.b.c.d, reserved blocks) is refused.
var globalUnicast6 = netip.MustParsePrefix("2000::/3")

// notPublic are the ranges that are never a public address, besides the
// ones netip.Addr's own methods find (private, loopback, link-local,
// multicast, unspecified). The IPv6 ones outside 2000::/3 are also refused
// by globalUnicast6 and are kept for clarity.
var notPublic = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),       // "this network"
	netip.MustParsePrefix("100.64.0.0/10"),   // carrier-grade NAT
	netip.MustParsePrefix("192.0.0.0/24"),    // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),    // documentation
	netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 relay anycast (old)
	netip.MustParsePrefix("198.18.0.0/15"),   // benchmarking
	netip.MustParsePrefix("198.51.100.0/24"), // documentation
	netip.MustParsePrefix("203.0.113.0/24"),  // documentation
	netip.MustParsePrefix("240.0.0.0/4"),     // reserved, and broadcast
	netip.MustParsePrefix("::/96"),           // IPv4-compatible (old)
	netip.MustParsePrefix("64:ff9b::/96"),    // NAT64: may reach a private IPv4
	netip.MustParsePrefix("64:ff9b:1::/48"),  // local NAT64
	netip.MustParsePrefix("100::/64"),        // discard
	netip.MustParsePrefix("2001::/32"),       // Teredo: may reach a private IPv4
	netip.MustParsePrefix("2001:db8::/32"),   // documentation
	netip.MustParsePrefix("2002::/16"),       // 6to4: may reach a private IPv4
	netip.MustParsePrefix("fec0::/10"),       // site-local (old)
	netip.MustParsePrefix("3fff::/20"),       // documentation
	netip.MustParsePrefix("5f00::/16"),       // segment routing
	netip.MustParsePrefix("2001:2::/48"),     // benchmarking
	netip.MustParsePrefix("2001:10::/28"),    // ORCHID
	netip.MustParsePrefix("2001:20::/28"),    // ORCHIDv2
	netip.MustParsePrefix("ff00::/8"),        // multicast (also caught below)
	netip.MustParsePrefix("fc00::/7"),        // unique local (also caught below)
	netip.MustParsePrefix("fe80::/10"),       // link-local (also caught below)
	netip.MustParsePrefix("::1/128"),         // loopback (also caught below)
}

// Public reports whether a is an ordinary public address that an
// integration may call. IPv4 inside IPv6 (::ffff:a.b.c.d) is judged as the IPv4
// address.
func Public(a netip.Addr) bool {
	if !a.IsValid() {
		return false
	}
	a = a.Unmap()
	if a.Zone() != "" {
		return false
	}
	if a.Is6() && !globalUnicast6.Contains(a) {
		return false
	}
	if a.IsPrivate() || a.IsLoopback() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() ||
		a.IsInterfaceLocalMulticast() || a.IsMulticast() || a.IsUnspecified() {
		return false
	}
	for _, p := range notPublic {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

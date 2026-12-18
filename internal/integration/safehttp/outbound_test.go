package safehttp

import (
	"bufio"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestParseOutbound(t *testing.T) {
	t.Parallel()
	o, err := ParseOutbound([]string{" 10.0.0.0/8", "fd00::/8", "192.168.1.5", "[fd00::5]", "Tracker.Corp.Example."}, "http://user:secret@proxy.corp.example:3128/")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(o.AllowList(), " "), "10.0.0.0/8 fd00::/8 192.168.1.5 fd00::5 tracker.corp.example"; got != want {
		t.Errorf("AllowList = %q, want %q", got, want)
	}
	if got := o.Proxy(); got != "http://proxy.corp.example:3128" {
		t.Errorf("Proxy = %q: want the address without the user name and password", got)
	}
	if o.Empty() {
		t.Error("Empty = true")
	}
	if z, err := ParseOutbound(nil, " "); err != nil || !z.Empty() || z.Proxy() != "" {
		t.Errorf("nothing set: %+v, %v; want the default", z, err)
	}
	for _, c := range []struct {
		allow []string
		proxy string
		want  string
	}{
		{allow: []string{""}, want: "empty entry"},
		{allow: []string{"10.0.0.0/33"}, want: "isn't a range"},
		{allow: []string{"10.1.0.0/8"}, want: "write 10.0.0.0/8"},
		{allow: []string{"0.0.0.0/0"}, want: "every address"},
		{allow: []string{"::/0"}, want: "every address"},
		{allow: []string{"::ffff:10.0.0.0/104"}, want: "as IPv4"},
		{allow: []string{"fe80::1%eth0"}, want: "zone"},
		{allow: []string{"*.corp.example"}, want: "has a *"},
		{allow: []string{"bad_host!"}, want: "isn't a range, an address or a host name"},
		{allow: []string{"10.0.0.1", "10.0.0.1/32"}, want: "twice"},
		{allow: []string{"a.example", "A.example."}, want: "twice"},
		{allow: make([]string, MaxAllow+1), want: "at most"},
		{proxy: "socks5://proxy:1080", want: "http:// or https://"},
		{proxy: "proxy.corp.example:3128", want: "http:// or https://"},
		{proxy: "http://user:secret@proxy/path", want: "take off"},
		{proxy: "http://user:secret@proxy:99999", want: "port"},
		{proxy: "http://proxy?x=1", want: "take off"},
	} {
		_, err := ParseOutbound(c.allow, c.proxy)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("ParseOutbound(%q, %q) = %v, want an error with %q", c.allow, c.proxy, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), "secret") {
			t.Errorf("the error shows the proxy's password: %v", err)
		}
	}
}

func TestOutboundAllows(t *testing.T) {
	t.Parallel()
	o, err := ParseOutbound([]string{"10.0.0.0/8", "fd00::/8", "tracker.corp.example"}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		host, addr string
		want       bool
	}{
		{"10.1.2.3", "10.1.2.3", true},
		{"[::ffff:10.1.2.3]", "::ffff:10.1.2.3", true},
		{"x.example", "fd00::1", true},
		{"tracker.corp.example", "192.168.9.9", true},
		{"TRACKER.corp.example.", "127.0.0.1", true},
		{"other.corp.example", "192.168.9.9", false},
		{"x.example", "172.16.0.1", false},
		{"x.example", "169.254.169.254", false},
	} {
		if got := o.allows(c.host, netip.MustParseAddr(c.addr)); got != c.want {
			t.Errorf("allows(%s, %s) = %v, want %v", c.host, c.addr, got, c.want)
		}
	}
	var none *Outbound
	if none.allows("10.0.0.1", netip.MustParseAddr("10.0.0.1")) {
		t.Error("no Outbound allows a private address")
	}
}

func TestAllowListLetsAPrivateAddressThrough(t *testing.T) {
	t.Parallel()
	srv, c, port := testServer(t, func(w http.ResponseWriter, r *http.Request) {})
	c.AllowAddr = nil
	if _, err := post(t, c, "https://127.0.0.1:"+port+"/hook"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("without an allow list: err = %v, want ErrBlocked", err)
	}
	o, err := ParseOutbound([]string{"127.0.0.0/8"}, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Outbound = &o
	resp, err := post(t, c, srv.URL+"/hook")
	if err != nil {
		t.Fatalf("an allowed range is refused: %v", err)
	}
	resp.Body.Close()
	if _, err := post(t, c, "https://[::1]:"+port+"/hook"); !errors.Is(err, ErrBlocked) {
		t.Errorf("an address outside the allow list: err = %v, want ErrBlocked", err)
	}
}

func TestAllowedHostName(t *testing.T) {
	t.Parallel()
	_, c, port := testServer(t, func(w http.ResponseWriter, r *http.Request) {})
	c.AllowAddr = nil
	c.Resolver = &fakeResolver{answers: [][]netip.Addr{addrs("127.0.0.1")}}
	o, err := ParseOutbound([]string{"tracker.corp.example"}, "")
	if err != nil {
		t.Fatal(err)
	}
	c.Outbound = &o
	if _, err := post(t, c, "https://other.corp.example:"+port+"/hook"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("a name not on the list: err = %v, want ErrBlocked", err)
	}
	// The allowed name passes the check; the test certificate isn't for it,
	// so the call fails at TLS, after the address check.
	_, err = post(t, c, "https://tracker.corp.example:"+port+"/hook")
	if err == nil || errors.Is(err, ErrBlocked) {
		t.Fatalf("an allowed name: err = %v, want a connection (TLS) error, not ErrBlocked", err)
	}
}

// connectProxy is a test proxy that answers CONNECT and records what it
// was asked for.
type connectProxy struct {
	ln      net.Listener
	mu      sync.Mutex
	targets []string
	auth    []string
	refuse  bool
	// local tunnels every CONNECT to 127.0.0.1 on the asked port, whatever
	// the host (the environment's proxy in TestMain).
	local bool
}

func startProxy(t *testing.T, refuse bool) *connectProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := &connectProxy{ln: ln, refuse: refuse}
	t.Cleanup(func() { ln.Close() })
	go p.accept()
	return p
}

func (p *connectProxy) accept() {
	for {
		conn, err := p.ln.Accept()
		if err != nil {
			return
		}
		go p.serve(conn)
	}
}

func (p *connectProxy) serve(conn net.Conn) {
	defer conn.Close()
	br := bufio.NewReader(conn)
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	p.mu.Lock()
	p.targets = append(p.targets, req.Host)
	p.auth = append(p.auth, req.Header.Get("Proxy-Authorization"))
	p.mu.Unlock()
	if req.Method != http.MethodConnect || p.refuse {
		io.WriteString(conn, "HTTP/1.1 403 Forbidden\r\nContent-Length: 0\r\n\r\n")
		return
	}
	target := req.Host
	if p.local {
		_, port, _ := net.SplitHostPort(req.Host)
		target = net.JoinHostPort("127.0.0.1", port)
	}
	up, err := net.Dial("tcp", target)
	if err != nil {
		io.WriteString(conn, "HTTP/1.1 502 Bad Gateway\r\nContent-Length: 0\r\n\r\n")
		return
	}
	defer up.Close()
	io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n")
	go io.Copy(up, br)
	io.Copy(conn, up)
}

func (p *connectProxy) seen() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...), append([]string(nil), p.auth...)
}

func TestCallsGoThroughTheProxyToTheCheckedAddress(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	proxy := startProxy(t, false)
	o, err := ParseOutbound([]string{"127.0.0.1"}, "http://bot:pa55@"+proxy.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	// The name resolves to the test server's address; the certificate is
	// for example.com, so TLS checks the name, not the address.
	c := &Client{
		TLS:      &tls.Config{RootCAs: pool},
		Resolver: &fakeResolver{answers: [][]netip.Addr{addrs("127.0.0.1")}},
		Outbound: &o,
	}
	resp, err := post(t, c, "https://example.com:"+u.Port()+"/hook")
	if err != nil {
		t.Fatalf("through the proxy: %v", err)
	}
	resp.Body.Close()
	if hits.Load() != 1 {
		t.Fatalf("the server got %d calls, want 1", hits.Load())
	}
	targets, auth := proxy.seen()
	if len(targets) != 1 || targets[0] != "127.0.0.1:"+u.Port() {
		t.Errorf("the proxy was asked for %q, want the checked address 127.0.0.1:%s, never the name", targets, u.Port())
	}
	if len(auth) != 1 || auth[0] != "Basic Ym90OnBhNTU=" {
		t.Errorf("Proxy-Authorization = %q, want the proxy's user and password", auth)
	}
}

func TestProxyStillRefusesPrivateAddresses(t *testing.T) {
	t.Parallel()
	proxy := startProxy(t, false)
	o, err := ParseOutbound(nil, "http://"+proxy.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Outbound: &o, Resolver: &fakeResolver{answers: [][]netip.Addr{addrs("10.0.0.1")}}}
	for _, raw := range []string{"https://127.0.0.1/hook", "https://internal.example/hook"} {
		if _, err := post(t, c, raw); !errors.Is(err, ErrBlocked) {
			t.Errorf("%s: err = %v, want ErrBlocked", raw, err)
		}
	}
	if targets, _ := proxy.seen(); len(targets) != 0 {
		t.Errorf("the proxy was asked for %q: a refused address must never reach it", targets)
	}
}

func TestProxyRefusal(t *testing.T) {
	t.Parallel()
	proxy := startProxy(t, true)
	o, err := ParseOutbound([]string{"127.0.0.1"}, "http://user:hidden@"+proxy.ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Outbound: &o}
	_, err = post(t, c, "https://127.0.0.1:443/hook?token=abc")
	var e *Error
	if !errors.As(err, &e) || e.Sent {
		t.Fatalf("err = %v, want nothing sent", err)
	}
	if !strings.Contains(e.Error(), "through the server's proxy") {
		t.Errorf("message = %q, want it to name the proxy", e.Error())
	}
	for _, secret := range []string{"hidden", "token", "abc"} {
		if strings.Contains(e.Error(), secret) {
			t.Errorf("message %q shows %q", e.Error(), secret)
		}
	}
}

func TestUnreachableProxy(t *testing.T) {
	t.Parallel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now
	o, err := ParseOutbound([]string{"127.0.0.1"}, "http://"+addr)
	if err != nil {
		t.Fatal(err)
	}
	c := &Client{Outbound: &o}
	_, err = post(t, c, "https://127.0.0.1:443/hook")
	var e *Error
	if !errors.As(err, &e) || e.Sent || !strings.Contains(e.Error(), "proxy") {
		t.Fatalf("err = %v, want a proxy error with nothing sent", err)
	}
}

// TestServerOutbound changes the package's server Outbound, so it isn't
// parallel.
func TestServerOutbound(t *testing.T) {
	t.Cleanup(func() { SetOutbound(Outbound{}) })
	if !ServerOutbound().Empty() {
		t.Fatal("the server Outbound isn't empty before SetOutbound")
	}
	a := netip.MustParseAddr("10.1.2.3")
	if Allowed("10.1.2.3", a) {
		t.Error("Allowed lets a private address through by default")
	}
	if !Allowed("example.com", netip.MustParseAddr("8.8.8.8")) {
		t.Error("Allowed refuses a public address")
	}
	o, err := ParseOutbound([]string{"10.0.0.0/8"}, "")
	if err != nil {
		t.Fatal(err)
	}
	SetOutbound(o)
	if !Allowed("10.1.2.3", a) {
		t.Error("Allowed refuses an address the operator allows")
	}
	if got := ServerOutbound().AllowList(); len(got) != 1 || got[0] != "10.0.0.0/8" {
		t.Errorf("ServerOutbound().AllowList() = %q", got)
	}

	// A Client without its own Outbound uses the server's.
	srv, c, _ := testServer(t, func(w http.ResponseWriter, r *http.Request) {})
	c.AllowAddr = nil
	if _, err := post(t, c, srv.URL+"/hook"); !errors.Is(err, ErrBlocked) {
		t.Fatalf("loopback isn't allowed by the server's list: err = %v, want ErrBlocked", err)
	}
	o, _ = ParseOutbound([]string{"127.0.0.1"}, "")
	SetOutbound(o)
	resp, err := post(t, c, srv.URL+"/hook")
	if err != nil {
		t.Fatalf("the server's allow list isn't used: %v", err)
	}
	resp.Body.Close()
}

// #2745: AllowedName matches a host name in the server's allow list as the
// calls do, and nothing else. Not parallel: it sets the server's Outbound.
func TestAllowedName(t *testing.T) {
	t.Cleanup(func() { SetOutbound(Outbound{}) })
	SetOutbound(Outbound{})
	if AllowedName("localhost") {
		t.Error("AllowedName allows localhost with nothing set")
	}
	o, err := ParseOutbound([]string{"localhost", "127.0.0.1", "10.0.0.0/8"}, "")
	if err != nil {
		t.Fatal(err)
	}
	SetOutbound(o)
	for _, h := range []string{"localhost", "LocalHost", "localhost."} {
		if !AllowedName(h) {
			t.Errorf("AllowedName(%q) = false, want true: it is listed", h)
		}
	}
	for _, h := range []string{"", ".", "app.localhost", "127.0.0.1", "10.1.2.3", "example.com"} {
		if AllowedName(h) {
			t.Errorf("AllowedName(%q) = true, want false: only listed names count", h)
		}
	}
}

// #2746: a host name in outbound.allow never reaches link-local or cloud
// metadata addresses, whatever it resolves to; a range or address entry
// that covers one still allows it.
func TestHostNameNeverReachesLinkLocalOrMetadata(t *testing.T) {
	t.Parallel()
	names, err := ParseOutbound([]string{"tracker.corp.example"}, "")
	if err != nil {
		t.Fatal(err)
	}
	listed, err := ParseOutbound([]string{"tracker.corp.example", "169.254.0.0/16", "fe80::/10", "fd00:ec2::254"}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{
		"169.254.169.254", "::ffff:169.254.169.254", "169.254.0.1", "169.254.255.255",
		"fe80::1", "febf:ffff::1", "fe80::1%eth0", "fd00:ec2::254",
	} {
		a := netip.MustParseAddr(addr)
		for _, host := range []string{"tracker.corp.example", "TRACKER.corp.example."} {
			if names.allows(host, a) {
				t.Errorf("a host name allows %s: a name never reaches link-local or metadata addresses", addr)
			}
		}
		if addr == "fe80::1%eth0" {
			continue // an address with a zone is never allowed, by any entry
		}
		if !listed.allows("tracker.corp.example", a) || !listed.allows("other.example", a) {
			t.Errorf("a range or address entry covering %s doesn't allow it", addr)
		}
	}
	// Every other private address a listed name resolves to is allowed as
	// before, including ones next to the metadata address.
	for _, addr := range []string{"10.1.2.3", "192.168.9.9", "127.0.0.1", "fd00:ec2::253", "fd00::1", "169.253.255.255", "::ffff:10.1.2.3"} {
		if !names.allows("tracker.corp.example", netip.MustParseAddr(addr)) {
			t.Errorf("a listed host name no longer reaches %s", addr)
		}
	}
}

// #2746: the call to a listed host name that resolves to a metadata or
// link-local address is refused before anything is sent, says what to list
// to allow it, and never shows the address.
func TestListedNameToMetadataIsRefused(t *testing.T) {
	t.Parallel()
	o, err := ParseOutbound([]string{"tracker.corp.example"}, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, answer := range [][]netip.Addr{
		addrs("169.254.169.254"),
		addrs("::ffff:169.254.169.254"),
		addrs("fd00:ec2::254"),
		addrs("fe80::1"),
		addrs("10.0.0.1", "169.254.169.254"), // one bad answer refuses them all
	} {
		c := &Client{Outbound: &o, Resolver: &fakeResolver{answers: [][]netip.Addr{answer}}}
		_, err := post(t, c, "https://tracker.corp.example/hook")
		if !errors.Is(err, ErrBlocked) {
			t.Fatalf("%v: err = %v, want ErrBlocked", answer, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "points to a private or local address") || !strings.Contains(msg, "list that address or its range in outbound.allow") {
			t.Errorf("%v: error %q doesn't say what to list to allow it", answer, msg)
		}
		for _, a := range answer {
			if strings.Contains(msg, a.Unmap().String()) {
				t.Errorf("%v: error %q shows the address", answer, msg)
			}
		}
	}
	// A name that isn't listed keeps the plain refusal.
	c := &Client{Outbound: &o, Resolver: &fakeResolver{answers: [][]netip.Addr{addrs("169.254.169.254")}}}
	_, err = post(t, c, "https://other.corp.example/hook")
	if !errors.Is(err, ErrBlocked) || strings.Contains(err.Error(), "outbound.allow") {
		t.Errorf("a name not on the list: err = %v, want the plain ErrBlocked refusal", err)
	}
}

// #2746: Allowed (the forms' check) agrees with the calls. Not parallel: it
// sets the server's Outbound.
func TestAllowedNeverReachesMetadataByName(t *testing.T) {
	t.Cleanup(func() { SetOutbound(Outbound{}) })
	meta := netip.MustParseAddr("169.254.169.254")
	o, err := ParseOutbound([]string{"tracker.corp.example"}, "")
	if err != nil {
		t.Fatal(err)
	}
	SetOutbound(o)
	if Allowed("tracker.corp.example", meta) {
		t.Error("Allowed lets a listed name reach the metadata address")
	}
	if !Allowed("tracker.corp.example", netip.MustParseAddr("10.0.0.1")) {
		t.Error("Allowed refuses a listed name's private address")
	}
	o, err = ParseOutbound([]string{"tracker.corp.example", "169.254.169.254"}, "")
	if err != nil {
		t.Fatal(err)
	}
	SetOutbound(o)
	if !Allowed("tracker.corp.example", meta) || !Allowed("169.254.169.254", meta) {
		t.Error("Allowed refuses the metadata address its address entry lists")
	}
}

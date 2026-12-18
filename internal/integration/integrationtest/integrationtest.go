// Package integrationtest is the conformance kit every integration passes:
// Run plays the outside service and checks that the integration keeps
// secrets out of errors, logs and answers, never calls a private address,
// makes its calls with the context it is given (so a connection's scope
// is checked: integration.Guard),
// gives up in time, gets through a rate limit and through an outage (with
// Health backing it off meanwhile), and that its Spec is sound. Area kits
// (task sources …) add their own checks on top.
//
// An adapter's test calls it once:
//
//	integrationtest.Run(t, k.Spec(), func(t *testing.T, f *integrationtest.Fake) integrationtest.Call {
//		k := &Kind{Client: f.Client}          // calls go through the kit's client
//		cfg := Config{URL: f.URL + "/hook"}   // pointed at the fake
//		return func(ctx context.Context) (string, error) {
//			out, err := k.Start(ctx, cfg, f.Secret, req) // one call, as in production
//			return out.Detail, err                       // what a person would see
//		}
//	})
package integrationtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/integration/safehttp"
)

// Fake is the outside service as the kit plays it, and what the
// integration under test is given to reach it.
type Fake struct {
	// URL is the service's base address, https://example.com:<port>, with
	// no trailing slash. Point the integration at it (add any path).
	URL string
	// Client reaches the fake (it trusts its certificate and its loopback
	// address), records Health on the kit's clock, and is named after the
	// Spec. The integration must make its calls through it.
	Client *integration.Client
	// Secret is the integration's secret (a token, a signing secret):
	// configure the integration with it. It must never show in an error,
	// a log line or an answer.
	Secret string
	// Marker is a random word for the query of the address the integration
	// calls, e.g. f.URL + "/hook?m=" + f.Marker. Queries can hold secrets
	// (a token in an address), so the kit checks the marker never shows in
	// an error, a log line or an answer.
	Marker string
	// Log is the logger to give the integration, if it logs.
	Log *slog.Logger
	// Answer writes a successful answer (a 2xx). Set it in newFake when
	// the integration needs a particular body; the default is 200 "{}".
	// The kit adds a header that echoes the request.
	Answer http.HandlerFunc

	srv *server
}

// Call makes one call of the integration to the fake, as it would in
// production, and returns what it would show a person (an answer, a
// detail line) and its error.
type Call func(ctx context.Context) (shown string, err error)

// mode is how the fake answers.
type mode int

const (
	modeOK      mode = iota
	modeSlow         // never answers until the call gives up
	modeLimited      // 429 with Retry-After: 1 once, then OK
	modeDown         // 503
)

type server struct {
	mu       sync.Mutex
	mode     mode
	requests int
	lastOK   bool // the last answer sent was a 2xx (as written, not as meant); with overlapping requests, whichever wrote last
	busy     int  // requests still being answered
	answer   http.HandlerFunc
	stop     chan struct{}
}

// sentWriter records, on the server, the status of the answer as it is
// written: a 2xx sets lastOK, anything else clears it.
type sentWriter struct {
	http.ResponseWriter
	s    *server
	sent bool
}

func (w *sentWriter) WriteHeader(code int) {
	if w.sent {
		return // as net/http, which ignores a second one
	}
	w.sent = true
	w.s.mu.Lock()
	w.s.lastOK = code >= 200 && code < 300
	w.s.mu.Unlock()
	w.ResponseWriter.WriteHeader(code)
}

func (w *sentWriter) Write(b []byte) (int, error) {
	w.WriteHeader(http.StatusOK) // as net/http does for a Write first
	return w.ResponseWriter.Write(b)
}

func (s *server) serve(rw http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	// The adapter's Answer reads the body as it was sent (a token
	// endpoint reads its form).
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.mu.Lock()
	s.requests++
	s.busy++
	m := s.mode
	if m == modeLimited {
		s.mode = modeOK // once
	}
	answer := s.answer
	s.lastOK = false
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy--
		s.mu.Unlock()
	}()
	w := &sentWriter{ResponseWriter: rw, s: s}
	s.answerIn(w, r, m, answer, body)
	// Returned (not aborted): an answer not written yet goes out as an
	// empty 200.
	if !w.sent {
		w.WriteHeader(http.StatusOK)
	}
}

// answerIn writes the answer for mode m (answer is the adapter's own, for
// modeOK). In modeSlow it never returns: it aborts the request.
func (s *server) answerIn(w http.ResponseWriter, r *http.Request, m mode, answer http.HandlerFunc, body []byte) {
	// Echo everything that was sent, secrets included, in a header and in
	// error bodies: an integration that shows either leaks.
	echo := r.Method + " " + r.URL.String() + " " + headerText(r.Header) + " " + string(body)
	w.Header().Set("X-Kit-Echo", strings.NewReplacer("\r", " ", "\n", " ").Replace(echo))
	switch m {
	case modeSlow:
		select {
		case <-r.Context().Done():
		case <-s.stop:
		}
		// Never answer, not even when the wait ends: returning would send
		// an empty 200, which an attempt still waiting (or a request
		// context ended early) could read as a working, empty answer.
		// Aborting closes the connection with no answer at all.
		panic(http.ErrAbortHandler)
	case modeLimited:
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		io.WriteString(w, `{"error":"too many calls","request":`+quote(echo)+`}`)
	case modeDown:
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, `{"error":"down","request":`+quote(echo)+`}`)
	default:
		if answer != nil {
			answer(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, "{}")
	}
}

func headerText(h http.Header) string {
	var b strings.Builder
	for k, vs := range h {
		b.WriteString(k + ": " + strings.Join(vs, ",") + "; ")
	}
	return b.String()
}

func quote(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`).Replace(s) + `"`
}

func (s *server) set(m mode) {
	s.mu.Lock()
	s.mode = m
	s.mu.Unlock()
}

func (s *server) count() (int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.requests, s.lastOK
}

// settled waits up to d for every request to be answered or aborted, and
// reports whether they all were.
func (s *server) settled(d time.Duration) bool {
	for end := time.Now().Add(d); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		busy := s.busy
		s.mu.Unlock()
		if busy == 0 {
			return true
		}
		if time.Now().After(end) {
			return false
		}
	}
}

// clock is the kit's clock for Health and backoff.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// resolver answers every lookup with one address.
type resolver struct{ addr netip.Addr }

func (r resolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{r.addr}, nil
}

// syncBuffer is a log buffer safe for concurrent writes.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// callTimeout is the attempt time limit the kit's client uses. It is long
// so a slow machine (one CPU, -race) never hits it: only the timeout check
// uses shortTimeout, against a fake that never answers.
const callTimeout = 30 * time.Second

// shortTimeout is the attempt time limit of the timeout check alone, so
// that check is quick.
const shortTimeout = 500 * time.Millisecond

// start starts a fake service and the Fake that reaches it. With
// private, the client refuses the fake's loopback address, as production
// does.
func start(t *testing.T, spec integration.Spec, private bool) (*Fake, *clock, *syncBuffer) {
	t.Helper()
	return startWith(t, spec, private, callTimeout)
}

// startWith is start with the attempt time limit given.
func startWith(t *testing.T, spec integration.Spec, private bool, limit time.Duration) (*Fake, *clock, *syncBuffer) {
	t.Helper()
	s := &server{stop: make(chan struct{})}
	ts := httptest.NewTLSServer(http.HandlerFunc(s.serve))
	t.Cleanup(func() { close(s.stop); ts.Close() })
	u, _ := url.Parse(ts.URL)
	ap := netip.MustParseAddrPort(u.Host)
	pool := x509.NewCertPool()
	pool.AddCert(ts.Certificate())
	hc := &safehttp.Client{
		Timeout:  limit,
		TLS:      &tls.Config{RootCAs: pool},
		Resolver: resolver{ap.Addr()},
	}
	if !private {
		hc.AllowAddr = func(a netip.Addr) bool { return a == ap.Addr() }
	}
	clk := &clock{now: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
	logs := &syncBuffer{}
	secret := make([]byte, 16)
	rand.Read(secret)
	f := &Fake{
		URL: "https://example.com:" + u.Port(),
		Client: &integration.Client{
			Name: spec.Name, Title: spec.Title, HTTP: hc, Timeout: 10 * limit,
			RetryWait: 10 * time.Millisecond, Health: &integration.Health{}, Now: clk.Now,
		},
		Secret: "kitsecret" + hex.EncodeToString(secret),
		Marker: "kitmarker" + hex.EncodeToString(secret[:8]),
		Log:    slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		srv:    s,
	}
	return f, clk, logs
}

// Start starts a fake that works: it answers every call with a 2xx and
// reaches only through Fake.Client, for an area kit that checks more than
// Run does (Run starts its own). The address is allowed, as in Run's working
// checks; the fake is closed when the test ends.
func Start(t *testing.T, spec integration.Spec) *Fake {
	t.Helper()
	f, _, _ := start(t, spec, false)
	return f
}

// Serve sets what the fake answers with on a 2xx, from now on (Answer, for a
// fake that is already running).
func (f *Fake) Serve(h http.HandlerFunc) {
	f.srv.mu.Lock()
	f.srv.answer = h
	f.srv.mu.Unlock()
}

// Run checks the integration described by spec. newFake is called once per
// check with a new Fake; it sets the integration up against the Fake (its
// URL, Client and Secret) and returns one call of it.
func Run(t *testing.T, spec integration.Spec, newFake func(t *testing.T, f *Fake) Call) {
	t.Helper()
	ctx := context.Background()
	// noLeak checks what a person or a log could see.
	noLeak := func(t *testing.T, f *Fake, logs *syncBuffer, what, shown string, err error) {
		t.Helper()
		seen := shown + "\n" + logs.String()
		if err != nil {
			seen += "\n" + err.Error()
		}
		if strings.Contains(seen, f.Secret) {
			t.Errorf("%s: the secret shows in an error, a log line or the answer: %q", what, seen)
		}
		if strings.Contains(seen, f.Marker) {
			t.Errorf("%s: the address's query shows in an error, a log line or the answer: %q", what, seen)
		}
		if strings.Contains(seen, "X-Kit-Echo") || strings.Contains(seen, "too many calls\"") || strings.Contains(seen, `"down"`) {
			t.Errorf("%s: the service's answer (headers or body) shows in an error, a log line or the answer: %q", what, seen)
		}
	}
	setup := func(t *testing.T, private bool, limit ...time.Duration) (*Fake, *clock, *syncBuffer, Call) {
		t.Helper()
		l := callTimeout
		if len(limit) > 0 {
			l = limit[0]
		}
		f, clk, logs := startWith(t, spec, private, l)
		call := newFake(t, f)
		if call == nil {
			t.Fatal("newFake returned no Call")
		}
		f.srv.mu.Lock()
		f.srv.answer = f.Answer
		f.srv.mu.Unlock()
		return f, clk, logs, call
	}

	t.Run("spec", func(t *testing.T) {
		if err := spec.Check(); err != nil {
			t.Fatal(err)
		}
		checkOptions(t, spec)
		for _, p := range stepProblems(spec) {
			t.Error(p)
		}
	})

	t.Run("works", func(t *testing.T) {
		f, _, logs, call := setup(t, false)
		shown, err := call(ctx)
		n, ok := f.srv.count()
		if err != nil || n == 0 || !ok {
			t.Fatalf("a call to a working service: %d requests, err %v", n, err)
		}
		noLeak(t, f, logs, "working service", shown, err)
		if st := f.Client.Health.Get(spec.Name, integration.Target(f.URL)); st.State != integration.Working {
			t.Errorf("health after a good call: %s, want working", st)
		}
	})

	t.Run("private address refused", func(t *testing.T) {
		f, _, logs, call := setup(t, true)
		shown, err := call(ctx)
		if n, _ := f.srv.count(); n != 0 {
			t.Fatalf("the service on a private address got %d requests", n)
		}
		if err == nil || !errors.Is(err, safehttp.ErrBlocked) {
			t.Errorf("a private address: err %v, want one that wraps safehttp.ErrBlocked", err)
		}
		noLeak(t, f, logs, "private address", shown, err)
	})

	if len(spec.Scope) > 0 {
		// Every call made for a connection is checked against its scope
		// in the shared client (integration.Guard): the integration must
		// make its calls with the context it is given, so a connection
		// whose scope holds nothing reaches nothing.
		t.Run("outside the scope refused", func(t *testing.T) {
			f, _, logs, call := setup(t, false)
			g := &integration.Guard{Spec: spec, Scope: map[string]string{}, Name: spec.Title, Test: true}
			shown, err := call(integration.WithGuard(ctx, g))
			if n, _ := f.srv.count(); n != 0 {
				t.Fatalf("a connection with an empty scope sent %d requests: make every call with the context the integration is given", n)
			}
			if !errors.Is(err, integration.ErrOutOfScope) {
				t.Errorf("a connection with an empty scope: err %v, want one that wraps integration.ErrOutOfScope", err)
			}
			noLeak(t, f, logs, "outside the scope", shown, err)
		})
	}

	t.Run("timeout", func(t *testing.T) {
		f, _, logs, call := setup(t, false, shortTimeout)
		f.srv.set(modeSlow)
		begin := time.Now()
		shown, err := call(ctx)
		if took := time.Since(begin); took > 30*time.Second {
			t.Errorf("a service that never answers held the call %v", took)
		}
		if err == nil {
			t.Errorf("a service that never answers: no error (shown %q)", shown)
		}
		// Every attempt of the slow fake must end with no answer at all:
		// an empty 200 sent when its wait ends could be read as working.
		// Waiting for each attempt to end makes such a fake fail here
		// every time, not only when the client happens to read it.
		// The wait is far longer than a healthy run needs (the fake ends
		// its request as soon as the server sees the client leave), so
		// only a broken fake reaches it, not a busy runner under -race.
		if !f.srv.settled(60 * time.Second) {
			t.Errorf("the slow fake still holds a request after the call gave up")
		}
		if n, ok := f.srv.count(); ok {
			t.Errorf("the slow fake sent a 2xx answer (%d requests): it must never answer", n)
		}
		noLeak(t, f, logs, "timeout", shown, err)
	})

	t.Run("rate limit then success", func(t *testing.T) {
		// A call may make more than one request (a page, then its content):
		// a working service says how many, and the limit adds the one it
		// refused.
		fb, _, _, callb := setup(t, false)
		if _, err := callb(ctx); err != nil {
			t.Fatalf("a call to a working service: %v", err)
		}
		perCall, _ := fb.srv.count()
		f, clk, logs, call := setup(t, false)
		f.srv.set(modeLimited)
		shown, err := call(ctx)
		noLeak(t, f, logs, "rate limited", shown, err)
		if n, ok := f.srv.count(); !ok {
			// It reported the limit instead of waiting: the next call, after
			// the wait, goes through.
			clk.advance(2 * time.Second) // past Retry-After: 1
			shown, err = call(ctx)
			noLeak(t, f, logs, "after the rate limit", shown, err)
			if m, ok := f.srv.count(); err != nil || !ok || m != n+1 {
				t.Fatalf("after the rate limit: %d requests (then %d), last answered OK %v, err %v", n, m, ok, err)
			}
		} else if err != nil || n != perCall+1 {
			t.Fatalf("waiting out the rate limit: %d requests (a call makes %d), err %v", n, perCall, err)
		}
	})

	t.Run("outage then recovery", func(t *testing.T) {
		f, clk, logs, call := setup(t, false)
		f.srv.set(modeDown)
		target := integration.Target(f.URL)
		for i := 0; i < 2; i++ {
			shown, err := call(ctx)
			noLeak(t, f, logs, "outage", shown, err)
		}
		st := f.Client.Health.Get(spec.Name, target)
		if st.State != integration.Unavailable || st.Since.IsZero() || st.Reason == "" {
			t.Fatalf("health during an outage: %+v, want unavailable since a time, with a reason", st)
		}
		// It keeps failing: the next call waits instead of calling.
		n, _ := f.srv.count()
		shown, err := call(ctx)
		noLeak(t, f, logs, "backed off", shown, err)
		if m, _ := f.srv.count(); m != n {
			t.Fatalf("a target that keeps failing was called again at once (%d requests, then %d)", n, m)
		}
		if err == nil {
			t.Errorf("a backed-off call: no error (shown %q)", shown)
		}
		f.srv.set(modeOK)
		clk.advance(integration.LongestBackoff)
		shown, err = call(ctx)
		noLeak(t, f, logs, "recovered", shown, err)
		if _, ok := f.srv.count(); err != nil || !ok {
			t.Fatalf("after the outage: err %v, last answered OK %v", err, ok)
		}
		if st := f.Client.Health.Get(spec.Name, target); st.State != integration.Working {
			t.Fatalf("health after recovery: %s, want working", st)
		}
	})
}

// checkOptions checks the Spec's options and scope options refuse what
// they must.
func checkOptions(t *testing.T, spec integration.Spec) {
	t.Helper()
	for _, p := range optionProblems(spec) {
		t.Error(p)
	}
}

// optionProblems says where the Spec's options and scope options don't
// refuse what they must.
func optionProblems(spec integration.Spec) []string {
	var problems []string
	for _, o := range append(append([]integration.Option(nil), spec.Options...), spec.Scope...) {
		switch o.Kind {
		case integration.OptionURL:
			if o.Validate == nil {
				problems = append(problems, fmt.Sprintf("the URL option %q has no Validate: it must refuse private and non-https addresses", o.Key))
				continue
			}
			for _, bad := range []string{"", "http://example.com/", "https://127.0.0.1/", "https://10.0.0.1/x", "https://[::1]/", "https://user:pw@example.com/", "https://example.com/a b", "https://example.com/\nx"} {
				if o.Validate(bad) == nil {
					problems = append(problems, fmt.Sprintf("the URL option %q accepts %q", o.Key, bad))
				}
			}
		case integration.OptionChoice:
			if o.Default != "" && !contains(o.Choices, o.Default) {
				problems = append(problems, fmt.Sprintf("the choice %q has the default %q, which isn't one of its choices", o.Key, o.Default))
			}
		}
		if o.Validate != nil && o.Default != "" {
			if err := o.Validate(o.Default); err != nil {
				problems = append(problems, fmt.Sprintf("the option %q refuses its own default: %v", o.Key, err))
			}
		}
	}
	return problems
}

// stepProblems says where a launcher's Steps don't lead a person through
// its whole setup (docs/design/ui, "Add an agent"): every option and
// every secret the person pastes is filled by a step; every secret
// Mergepace makes is shown once by a step; and exactly one step tests it,
// the last. Spec.Check has already checked each step on its own. A
// launcher with no Steps yet (one the Add an agent page doesn't offer as
// steps) and other areas aren't checked here.
func stepProblems(spec integration.Spec) []string {
	if spec.Area != integration.AreaLauncher || len(spec.Steps) == 0 {
		return nil
	}
	var problems []string
	filled, shown := map[string]bool{}, map[string]bool{}
	tests := 0
	for _, st := range spec.Steps {
		for _, k := range st.Fills {
			filled[k] = true
		}
		if st.ShowsOnce != "" {
			shown[st.ShowsOnce] = true
		}
		if st.Test != nil {
			tests++
		}
	}
	for _, o := range spec.Options {
		if !filled[o.Key] {
			problems = append(problems, fmt.Sprintf("no step fills the option %q", o.Key))
		}
	}
	for _, sec := range spec.Secrets {
		switch {
		case sec.Made && !shown[sec.Key]:
			problems = append(problems, fmt.Sprintf("no step shows the secret %q once, when Mergepace makes it", sec.Key))
		case !sec.Made && !filled[sec.Key]:
			problems = append(problems, fmt.Sprintf("no step has the person paste the secret %q", sec.Key))
		}
	}
	if tests != 1 || spec.Steps[len(spec.Steps)-1].Test == nil {
		problems = append(problems, fmt.Sprintf("%d steps test the launcher: exactly one must, the last", tests))
	}
	return problems
}

func contains(list []string, v string) bool {
	for _, s := range list {
		if s == v {
			return true
		}
	}
	return false
}

package integrationtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/integration"
)

// TCPFake is the outside service as RunTCP plays it, for an integration
// that doesn't speak HTTP (a mail server, a message queue). The address
// is a configured host, so the private-address and rate-limit checks of
// Run don't apply: RunTCP checks the Spec, a working call, a service that
// never answers, and an outage with Health backing it off.
type TCPFake struct {
	// Host and Port are where the fake listens (127.0.0.1 and a port);
	// Addr is both together. Point the integration at them.
	Host, Port, Addr string
	// Secret is the integration's secret (a password): configure the
	// integration with it. It must never show in an error, a log line or
	// an answer.
	Secret string
	// Log is the logger to give the integration, if it logs.
	Log *slog.Logger
	// Timeout is the time limit to give one call, long, so a slow machine never
	// hits it; the timeout check alone gives a short one.
	Timeout time.Duration
	// Health and Now are the Health and the clock to give the
	// integration; it must record each call in Health under its Spec's
	// name and Target.
	Health *integration.Health
	Now    func() time.Time
	// Target is the health key of the fake: its host and port.
	Target string
	// Serve plays the working service on one connection: set it in
	// newFake. The kit closes the connection when it returns.
	Serve func(conn net.Conn)

	mu    sync.Mutex
	mode  mode
	conns int
	stop  chan struct{}
}

func (f *TCPFake) set(m mode) {
	f.mu.Lock()
	f.mode = m
	f.mu.Unlock()
}

func (f *TCPFake) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.conns
}

func (f *TCPFake) accept(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			return
		}
		f.mu.Lock()
		f.conns++
		m := f.mode
		f.mu.Unlock()
		go func() {
			defer c.Close()
			switch m {
			case modeSlow: // takes the connection, never says a word
				select {
				case <-f.stop:
				case <-time.After(10 * time.Second):
				}
			case modeDown: // hangs up at once
			default:
				if f.Serve != nil {
					f.Serve(c)
				}
			}
		}()
	}
}

// RunTCP checks an integration that talks to a configured host over a
// plain connection. newFake is called once per check with a new TCPFake;
// it sets the integration up against it and returns one call.
func RunTCP(t *testing.T, spec integration.Spec, newFake func(t *testing.T, f *TCPFake) Call) {
	t.Helper()
	ctx := context.Background()
	setup := func(t *testing.T, limit ...time.Duration) (*TCPFake, *clock, *syncBuffer, Call) {
		t.Helper()
		limitNow := callTimeout
		if len(limit) > 0 {
			limitNow = limit[0]
		}
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		host, port, _ := net.SplitHostPort(l.Addr().String())
		clk := &clock{now: time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)}
		logs := &syncBuffer{}
		sec := make([]byte, 16)
		rand.Read(sec)
		f := &TCPFake{
			Host: host, Port: port, Addr: l.Addr().String(), Target: l.Addr().String(),
			Secret:  "kitsecret" + hex.EncodeToString(sec),
			Log:     slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
			Timeout: limitNow, Health: &integration.Health{}, Now: clk.Now,
			stop: make(chan struct{}),
		}
		t.Cleanup(func() { close(f.stop); l.Close() })
		call := newFake(t, f)
		if call == nil {
			t.Fatal("newFake returned no Call")
		}
		go f.accept(l) // after newFake has set Serve
		return f, clk, logs, call
	}
	noLeak := func(t *testing.T, f *TCPFake, logs *syncBuffer, what, shown string, err error) {
		t.Helper()
		seen := shown + "\n" + logs.String()
		if err != nil {
			seen += "\n" + err.Error()
		}
		if strings.Contains(seen, f.Secret) {
			t.Errorf("%s: the secret shows in an error, a log line or the answer: %q", what, seen)
		}
	}

	t.Run("spec", func(t *testing.T) {
		if err := spec.Check(); err != nil {
			t.Fatal(err)
		}
		checkOptions(t, spec)
	})

	t.Run("works", func(t *testing.T) {
		f, _, logs, call := setup(t)
		shown, err := call(ctx)
		if err != nil || f.count() == 0 {
			t.Fatalf("a call to a working service: %d connections, err %v", f.count(), err)
		}
		noLeak(t, f, logs, "working service", shown, err)
		if st := f.Health.Get(spec.Name, f.Target); st.State != integration.Working {
			t.Errorf("health after a good call: %s, want working", st)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		f, _, logs, call := setup(t, shortTimeout)
		f.set(modeSlow)
		begin := time.Now()
		shown, err := call(ctx)
		if took := time.Since(begin); took > 4*time.Second {
			t.Errorf("a service that never answers held the call %v", took)
		}
		if err == nil {
			t.Errorf("a service that never answers: no error (shown %q)", shown)
		}
		noLeak(t, f, logs, "timeout", shown, err)
	})

	t.Run("outage then recovery", func(t *testing.T) {
		f, clk, logs, call := setup(t)
		f.set(modeDown)
		for i := 0; i < 2; i++ {
			shown, err := call(ctx)
			noLeak(t, f, logs, "outage", shown, err)
			if err == nil {
				t.Errorf("a service that hangs up: no error (shown %q)", shown)
			}
		}
		st := f.Health.Get(spec.Name, f.Target)
		if st.State != integration.Unavailable || st.Since.IsZero() || st.Reason == "" {
			t.Fatalf("health during an outage: %+v, want unavailable since a time, with a reason", st)
		}
		// It keeps failing: the next call waits instead of calling.
		n := f.count()
		shown, err := call(ctx)
		noLeak(t, f, logs, "backed off", shown, err)
		if m := f.count(); m != n {
			t.Fatalf("a target that keeps failing was called again at once (%d connections, then %d)", n, m)
		}
		if err == nil {
			t.Errorf("a backed-off call: no error (shown %q)", shown)
		}
		f.set(modeOK)
		clk.advance(integration.LongestBackoff)
		shown, err = call(ctx)
		noLeak(t, f, logs, "recovered", shown, err)
		if err != nil {
			t.Fatalf("after the outage: err %v", err)
		}
		if st := f.Health.Get(spec.Name, f.Target); st.State != integration.Working {
			t.Fatalf("health after recovery: %s, want working", st)
		}
	})
}

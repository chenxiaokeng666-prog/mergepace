package launcher

import (
	"context"
	"sync"
)

// Fake is a Kind for tests in other packages. It records every Start and
// answers with the outcome (or error) set with SetOutcome; by default
// ResultSent. Hold makes the next Starts wait until Release, or until
// their context ends, to test timeouts. It is safe for concurrent use.
//
// Set the exported fields before the Fake is used.
type Fake struct {
	// KindName is what Name returns; "fake" when empty.
	KindName string
	// URLErr is what CheckURL returns.
	URLErr error
	// Pasted is what PastedSecret returns.
	Pasted bool
	// Limit is what HourlyLimit returns.
	Limit int

	mu      sync.Mutex
	set     bool
	outcome Outcome
	err     error
	hold    chan struct{}
	calls   []FakeCall
}

// FakeCall is one Start a Fake received. It is a test double: it keeps
// the secret it was given, so a test can check the right one was opened.
type FakeCall struct {
	Launcher Launcher
	Secret   string
	Request  Request
}

var _ Kind = (*Fake)(nil)

// Name returns KindName, or "fake".
func (f *Fake) Name() string {
	if f.KindName == "" {
		return "fake"
	}
	return f.KindName
}

// CheckURL returns URLErr.
func (f *Fake) CheckURL(string) error { return f.URLErr }

// PastedSecret returns Pasted.
func (f *Fake) PastedSecret() bool { return f.Pasted }

// HourlyLimit returns Limit.
func (f *Fake) HourlyLimit() int { return f.Limit }

// SetOutcome sets what the next Starts answer.
func (f *Fake) SetOutcome(o Outcome, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.set, f.outcome, f.err = true, o, err
}

// Hold makes Starts wait until Release (or until their context ends).
func (f *Fake) Hold() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hold == nil {
		f.hold = make(chan struct{})
	}
}

// Release lets the waiting Starts answer, and stops holding new ones.
func (f *Fake) Release() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.hold != nil {
		close(f.hold)
		f.hold = nil
	}
}

// Calls returns the Starts received so far, oldest first.
func (f *Fake) Calls() []FakeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]FakeCall(nil), f.calls...)
}

// Start records the call, waits while held, then answers. When its context
// ends while it waits, it answers ResultPending with the context's error,
// the way a real kind answers a timeout.
func (f *Fake) Start(ctx context.Context, l Launcher, secret string, req Request) (Outcome, error) {
	f.mu.Lock()
	f.calls = append(f.calls, FakeCall{Launcher: l, Secret: secret, Request: req})
	hold := f.hold
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return Outcome{Result: ResultPending, Detail: "no answer before the time ran out; the agent may have started"}, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.set {
		return Outcome{Result: ResultSent, Detail: "started"}, nil
	}
	return f.outcome, f.err
}

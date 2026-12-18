package web

import (
	"context"
	"net/http"
	"reflect"
	"sort"
	"sync"
	"testing"
	"time"
)

// inFlightHost counts the code host calls under way at once, holding
// each a little so calls that overlap are seen to. With one set, it lets
// only one through at a time (the reads as they were, one after another).
type inFlightHost struct {
	inner http.RoundTripper
	hold  time.Duration
	one   bool

	mu       sync.Mutex
	serial   sync.Mutex
	now, max int
	calls    []string
}

func (h *inFlightHost) RoundTrip(r *http.Request) (*http.Response, error) {
	if h.one {
		h.serial.Lock()
		defer h.serial.Unlock()
	}
	h.mu.Lock()
	h.now++
	h.max = max(h.max, h.now)
	h.calls = append(h.calls, r.Method+" "+r.URL.Path)
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.now--
		h.mu.Unlock()
	}()
	select {
	case <-time.After(h.hold):
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	return h.inner.RoundTrip(r)
}

// counted reads pull request 42's facts on a fresh site through an
// inFlightHost.
func countedFacts(t *testing.T, one bool) (facts any, calls []string, most int) {
	t.Helper()
	_, app, _ := mergeSite(t)
	inner := app.GitHub.HTTP.Transport
	if inner == nil {
		inner = http.DefaultTransport
	}
	host := &inFlightHost{inner: inner, hold: 5 * time.Millisecond, one: one}
	app.GitHub.HTTP.Transport = host
	start := time.Now()
	f, err := app.prFacts(context.Background(), "acme/app", 42)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("one at a time %v: read in %v", one, time.Since(start)) // shown, never asserted
	f.HeadAge = 0                                                  // the time since the push: later on a slower read
	host.mu.Lock()
	defer host.mu.Unlock()
	calls = append([]string(nil), host.calls...)
	sort.Strings(calls)
	return f, calls, host.max
}

// A pull request's facts are read with the reads that don't wait on each
// other under way together, not one after another: the same facts, from
// the same calls, in less time.
func TestFactsReadsInParallel(t *testing.T) {
	t.Parallel()

	oneFacts, oneCalls, oneMost := countedFacts(t, true)
	if oneMost != 1 {
		t.Fatalf("serial host let %d through at once", oneMost)
	}
	facts, calls, most := countedFacts(t, false)
	t.Logf("%d calls, at most %d at once", len(calls), most)
	if most < 2 {
		t.Errorf("at most %d call at once: the reads still run one after another", most)
	}
	if !reflect.DeepEqual(facts, oneFacts) {
		t.Errorf("facts differ:\n%+v\n%+v", facts, oneFacts)
	}
	if len(calls) > len(oneCalls) || !reflect.DeepEqual(calls, oneCalls) {
		t.Errorf("calls differ:\n%v\n%v", calls, oneCalls)
	}
}

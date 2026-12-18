package mergequeue

import (
	"context"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/integration"
)

type fakeQueue struct{}

func (fakeQueue) Name() string { return "fake_queue" }
func (fakeQueue) Spec() integration.Spec {
	return integration.Spec{Name: "fake_queue", Title: "Fake queue", Area: Area, Docs: "docs/merge-queue.md"}
}
func (fakeQueue) Enqueue(context.Context, string, int, string) error { return nil }
func (fakeQueue) Event() string                                      { return "fake_event" }
func (fakeQueue) CIExample() string                                  { return "" }
func (fakeQueue) Health(context.Context) error                       { return nil }
func (fakeQueue) Delivery(string, string) Delivery                   { return NotQueue }
func (fakeQueue) QueuedPull(string) (int, string, bool)              { return 0, "", false }
func (fakeQueue) DequeueReason(string) (string, bool)                { return "", false }

func TestRegistry(t *testing.T) {
	t.Parallel()
	var r Registry
	r.Register(fakeQueue{})
	q, ok := r.Lookup("fake_queue")
	if !ok || q.Spec().Area != "merge" || !strings.HasPrefix(q.Spec().Docs, "docs/") {
		t.Fatalf("lookup: %v %v", q, ok)
	}
}

func TestFullSHA(t *testing.T) {
	t.Parallel()
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for s, want := range map[string]bool{
		sha:                  true,
		sha + sha[:24]:       true,
		"abc123":             false,
		strings.ToUpper(sha): false,
		sha[:39] + "g":       false,
		"":                   false,
	} {
		if FullSHA(s) != want {
			t.Errorf("FullSHA(%q) = %v", s, !want)
		}
	}
}

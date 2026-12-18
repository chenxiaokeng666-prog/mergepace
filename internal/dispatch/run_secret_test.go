package dispatch

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/launcher"
)

func TestRunOpensNoSecretItCantOpen(t *testing.T) {
	h := newHarness(t)
	l := h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	l.Sealed = h.sealer.Seal("l-otherlauncher", testSecret) // sealed for another launcher
	h.freeTask()
	h.run()
	made := h.store.made(0)
	if len(made) != 1 || made[0].Result != launcher.ResultFailed || len(h.kind.Calls()) != 0 {
		t.Fatalf("with a secret that can't be opened: %+v, %d sent", made, len(h.kind.Calls()))
	}
	if d := h.store.details[made[0].ID]; !strings.Contains(d, "paste it again") {
		t.Fatalf("detail: %q", d)
	}
	h.checkLogs()
}

// failOpener fails every open with err.
type failOpener struct{ err error }

func (o failOpener) Open(string, []byte) (string, error) { return "", o.err }

// When the organization's key can't be read (the database, #983), the
// secret isn't called broken: no failed start is recorded, nobody is asked
// to paste it again, and the launcher isn't held back, so the next run
// starts once the key reads.
func TestRunKeyNotReadIsNotABrokenSecret(t *testing.T) {
	h := newHarness(t)
	h.addLauncher("l-builder00001", "acme/app", launcher.RoleBuilder)
	h.freeTask()
	h.runner.Sealer = failOpener{err: errors.New("reading the organization's key: database down")}
	h.run()
	if made := h.store.made(0); len(made) != 0 || len(h.kind.Calls()) != 0 {
		t.Fatalf("with a key that can't be read: %+v recorded, %d sent", made, len(h.kind.Calls()))
	}
	if !strings.Contains(h.logs.String(), "the organization's key can't be read now") || strings.Contains(h.logs.String(), "paste") {
		t.Fatalf("logs:\n%s", h.logs.String())
	}
	h.runner.Sealer = h.sealer
	h.clock.Add(time.Minute)
	h.run()
	if n := len(h.kind.Calls()); n != 1 {
		t.Fatalf("%d starts once the key reads, want 1 (the connection was held back)\n%s", n, h.logs.String())
	}
	h.checkLogs()
}

// ctxOpener records the context it opens with; Open, without one, fails.
type ctxOpener struct{ got context.Context }

func (o *ctxOpener) Open(string, []byte) (string, error) {
	return "", errors.New("opened without the context")
}

func (o *ctxOpener) OpenContext(ctx context.Context, _ string, _ []byte) (string, error) {
	o.got = ctx
	return "plain", nil
}

// openOnly is an Opener without a context.
type openOnly struct{}

func (openOnly) Open(string, []byte) (string, error) { return "plain", nil }

// A launcher's secret sealed with its organization's key is opened with
// the start's context (#983), so a cancelled start doesn't wait for the
// key; an Opener without one still works.
func TestOpenSecretUsesTheStartsContext(t *testing.T) {
	t.Parallel()
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "start")
	o := &ctxOpener{}
	if got, err := openSecret(ctx, o, "l-1", nil); err != nil || got != "plain" || o.got.Value(key{}) != "start" {
		t.Errorf("openSecret = %q, %v", got, err)
	}
	if got, err := openSecret(ctx, openOnly{}, "l-1", nil); err != nil || got != "plain" {
		t.Errorf("without a context: %q, %v", got, err)
	}
}

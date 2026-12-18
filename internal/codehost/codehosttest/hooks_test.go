package codehosttest

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

const kitHookURL = "https://mergepace.example/hooks/fake"

func newHookFixture(h codehost.Hooker, f *Fake) HookFixture {
	f.AddRepo("r1", "acme/app")
	return HookFixture{
		Hooker: h, RepoID: "r1", HookURL: kitHookURL,
		Deliver: func(body []byte) []http.Header { return f.Deliver("r1", kitHookURL, body) },
	}
}

func TestFakePassesTheHookKit(t *testing.T) {
	t.Parallel()
	RunHooker(t, func(*testing.T) HookFixture { f := NewFake(); return newHookFixture(f, f) })
}

// keepsOld is a broken host: with replace it says it wrote but keeps the
// hook's old secret.
type keepsOld struct{ *Fake }

func (k keepsOld) EnsureWebhook(ctx context.Context, id, hookURL string, secret []byte, replace bool) (bool, error) {
	wrote, err := k.Fake.EnsureWebhook(ctx, id, hookURL, secret, false)
	return wrote || replace && err == nil, err
}

// addsAgain is a broken host: it adds a hook on every call, never looking
// for the one already there.
type addsAgain struct{ *Fake }

func (a addsAgain) EnsureWebhook(_ context.Context, id, hookURL string, secret []byte, _ bool) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.repos[id].addHook(hookURL, secret)
	return true, nil
}

// leaky is a broken host whose refusals hold the secret they were given.
type leaky struct{ *Fake }

func (l leaky) CheckEvent(h http.Header, body, secret []byte) error {
	if err := l.Fake.CheckEvent(h, body, secret); err != nil {
		return &leakErr{string(secret)}
	}
	return nil
}

type leakErr struct{ s string }

func (e *leakErr) Error() string { return "refused with secret " + e.s }

func TestHookKitCatchesBrokenHosts(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		host func(*Fake) codehost.Hooker
		// fails are the checks that must report a problem; every other check
		// must pass, so each catches what it is for.
		fails []string
		want  string
	}{
		{"keeps the old secret on replace", func(f *Fake) codehost.Hooker { return keepsOld{f} },
			[]string{"a replaced secret reaches the hook"}, "want it accepted"},
		{"adds a second hook at one address", func(f *Fake) codehost.Hooker { return addsAgain{f} },
			[]string{"ensuring again writes nothing", "a replaced secret reaches the hook", "an unusable secret or address writes nothing"}, "want exactly one"},
		{"puts the secret in an error", func(f *Fake) codehost.Hooker { return leaky{f} },
			[]string{"events check with the hook's secret only", "a replaced secret reaches the hook"}, "holds a secret"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			var found bool
			for _, c := range hookChecks {
				f := NewFake()
				got := c.run(context.Background(), newHookFixture(tt.host(f), f))
				mustFail := false
				for _, n := range tt.fails {
					mustFail = mustFail || n == c.name
				}
				if mustFail != (len(got) > 0) {
					t.Errorf("check %q found %q, want problems: %v", c.name, got, mustFail)
				}
				found = found || strings.Contains(strings.Join(got, "\n"), tt.want)
			}
			if !found {
				t.Errorf("no check said %q", tt.want)
			}
		})
	}
}

func TestFakeDeclaresWebhooksWithoutEvents(t *testing.T) {
	t.Parallel()
	caps := NewFake().Caps()
	if !caps.Has(codehost.CapWebhooks) || caps.Has(codehost.CapEvents) {
		t.Errorf("Caps = %v: want webhooks, and no events in", caps)
	}
}

func TestFakeWebhookOnUnknownRepoIsNotFound(t *testing.T) {
	t.Parallel()
	f := NewFake()
	if wrote, err := f.EnsureWebhook(context.Background(), "nope", kitHookURL, secretA, false); wrote || err != codehost.ErrNotFound {
		t.Errorf("EnsureWebhook = %v, %v; want false, ErrNotFound", wrote, err)
	}
	if hs := f.Deliver("nope", kitHookURL, kitBody); len(hs) != 0 {
		t.Errorf("Deliver = %v; want nothing", hs)
	}
}

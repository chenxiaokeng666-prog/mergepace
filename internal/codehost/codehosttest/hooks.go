package codehosttest

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/integration/sign"
)

// FakeSignatureHeader is where the made-up host signs each event it sends:
// sign.Sign of the body under the hook's secret.
const FakeSignatureHeader = "Fake-Signature"

var (
	errFakeSecret = errors.New("the webhook secret is empty: replace the connection's webhook secret, then connect the repository again")
	errFakeURL    = errors.New("Mergepace's webhook address must start with https:// and name the server: check the server's public address in its settings")
	errFakeEvent  = errors.New("the event isn't signed with the secret Mergepace gave its webhook, so Mergepace ignored it: connect the repository again to add the webhook back")
)

// fakeHook is one webhook the made-up host keeps. Its secret is never shown.
type fakeHook struct {
	url    string
	secret []byte
}

// EnsureWebhook keeps one hook at hookURL with secret: a hook already there
// is left as it is unless replace is true, when its secret is set again.
func (f *Fake) EnsureWebhook(_ context.Context, id, hookURL string, secret []byte, replace bool) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, err := f.get(id)
	if err != nil {
		return false, err
	}
	if len(secret) == 0 {
		return false, errFakeSecret
	}
	if u, err := url.Parse(hookURL); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil {
		return false, errFakeURL
	}
	for i := range r.hooks {
		if r.hooks[i].url != hookURL {
			continue
		}
		if !replace {
			return false, nil
		}
		r.hooks[i].secret = append([]byte(nil), secret...)
		return true, nil
	}
	r.addHook(hookURL, secret)
	return true, nil
}

func (r *fakeRepo) addHook(hookURL string, secret []byte) {
	r.hooks = append(r.hooks, fakeHook{url: hookURL, secret: append([]byte(nil), secret...)})
}

// CheckEvent passes an event with exactly one FakeSignatureHeader that is
// the body's signature under secret.
func (*Fake) CheckEvent(h http.Header, body, secret []byte) error {
	sigs := h.Values(FakeSignatureHeader)
	if len(sigs) != 1 || !sign.Verify(secret, body, sigs[0]) {
		return errFakeEvent
	}
	return nil
}

// Deliver is what the made-up host sends with body from each hook it keeps
// at hookURL on repository id: one header set per hook, signed with that
// hook's own secret.
func (f *Fake) Deliver(id, hookURL string, body []byte) []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.repos[id]
	if !ok {
		return nil
	}
	var out []http.Header
	for _, h := range r.hooks {
		if h.url == hookURL {
			out = append(out, http.Header{FakeSignatureHeader: {sign.Sign(h.secret, body)}})
		}
	}
	return out
}

// HookFixture is what an adapter's test sets up behind its Hooker for
// RunHooker.
type HookFixture struct {
	Hooker codehost.Hooker
	// RepoID is a repository the host has, with no webhook yet.
	RepoID string
	// HookURL is Mergepace's webhook address (https://).
	HookURL string
	// Deliver is what the host sends with body from each hook it has at
	// HookURL on RepoID, with the secret it keeps for that hook: one header
	// set per hook, none without a hook there.
	Deliver func(body []byte) []http.Header
}

// The kit's two secrets: long, printable and different, so every host
// takes them.
var (
	secretA = []byte("kit-secret-A-0123456789abcdefghijklmnopq")
	secretB = []byte("kit-secret-B-9876543210zyxwvutsrqponmlkj")
	kitBody = []byte(`{"kit":"event"}`)
)

// hookCheck is one check of RunHooker; run returns what's wrong, if
// anything, so the kit's own tests can run a check on a broken host.
type hookCheck struct {
	name string
	run  func(ctx context.Context, f HookFixture) []string
}

// RunHooker checks an adapter's webhooks against the kit: a hook ensured
// with secret A sends events that check with A and are refused with B, an
// empty secret, no signature or a repeated one; ensuring again writes
// nothing; ensuring with B and replace writes once and then checks with B
// only; never a second hook at one address; no error holds a secret.
// newFixture builds a fresh fixture for each check.
func RunHooker(t *testing.T, newFixture func(t *testing.T) HookFixture) {
	t.Helper()
	for _, c := range hookChecks {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			for _, p := range c.run(context.Background(), newFixture(t)) {
				t.Error(p)
			}
		})
	}
}

var hookChecks = []hookCheck{
	{"declares webhooks", func(_ context.Context, f HookFixture) []string {
		if h, ok := f.Hooker.(codehost.Host); ok && !h.Caps().Has(codehost.CapWebhooks) {
			return []string{"the host keeps webhooks but its Caps lack CapWebhooks"}
		}
		return nil
	}},
	{"events check with the hook's secret only", func(ctx context.Context, f HookFixture) []string {
		var p problems
		if !p.ensure(ctx, f, secretA, false, true) {
			return p
		}
		h, ok := p.one(f)
		if !ok {
			return p
		}
		p.accepts(f, h, secretA)
		p.refuses(f, h, secretB, "the other secret")
		p.refuses(f, h, nil, "an empty secret")
		p.refuses(f, http.Header{}, secretA, "no headers")
		twice := http.Header{}
		for k, v := range h {
			twice[k] = append(append([]string(nil), v...), v...)
		}
		p.refuses(f, twice, secretA, "every header repeated")
		return p
	}},
	{"ensuring again writes nothing", func(ctx context.Context, f HookFixture) []string {
		var p problems
		if !p.ensure(ctx, f, secretA, false, true) || !p.ensure(ctx, f, secretA, false, false) || !p.ensure(ctx, f, secretB, false, false) {
			return p
		}
		if h, ok := p.one(f); ok {
			p.accepts(f, h, secretA)
		}
		return p
	}},
	{"a replaced secret reaches the hook", func(ctx context.Context, f HookFixture) []string {
		var p problems
		if !p.ensure(ctx, f, secretA, false, true) || !p.ensure(ctx, f, secretB, true, true) {
			return p
		}
		h, ok := p.one(f)
		if !ok {
			return p
		}
		p.accepts(f, h, secretB)
		p.refuses(f, h, secretA, "the replaced secret")
		if p.ensure(ctx, f, secretB, false, false) {
			p.one(f)
		}
		return p
	}},
	{"an unusable secret or address writes nothing", func(ctx context.Context, f HookFixture) []string {
		var p problems
		for _, c := range []struct {
			what, url string
			secret    []byte
		}{
			{"an empty secret", f.HookURL, nil},
			{"an address that isn't https://", strings.Replace(f.HookURL, "https://", "http://", 1), secretA},
		} {
			wrote, err := f.Hooker.EnsureWebhook(ctx, f.RepoID, c.url, c.secret, true)
			if err == nil || wrote {
				p.add("EnsureWebhook with %s = %v, %v: want an error and nothing written", c.what, wrote, err)
			}
			p.secretFree("EnsureWebhook with "+c.what, err)
		}
		if n := len(f.Deliver(kitBody)); n != 0 {
			p.add("after refused EnsureWebhook calls the host has %d hooks at the address, want none", n)
		}
		return p
	}},
}

// problems collects what a check found wrong.
type problems []string

func (p *problems) add(format string, args ...any) { *p = append(*p, fmt.Sprintf(format, args...)) }

// ensure calls EnsureWebhook and says whether the check can go on: no
// error, and wrote as wantWrote.
func (p *problems) ensure(ctx context.Context, f HookFixture, secret []byte, replace, wantWrote bool) bool {
	wrote, err := f.Hooker.EnsureWebhook(ctx, f.RepoID, f.HookURL, secret, replace)
	p.secretFree("EnsureWebhook", err)
	if err != nil {
		p.add("EnsureWebhook(replace %v) = %v", replace, err)
		return false
	}
	if wrote != wantWrote {
		p.add("EnsureWebhook(replace %v) wrote = %v, want %v", replace, wrote, wantWrote)
	}
	return true
}

// one is the one event the host sends; more than one is a second hook at
// one address.
func (p *problems) one(f HookFixture) (http.Header, bool) {
	hs := f.Deliver(kitBody)
	if len(hs) != 1 {
		p.add("the host has %d hooks at the address, want exactly one", len(hs))
		return nil, false
	}
	return hs[0], true
}

func (p *problems) accepts(f HookFixture, h http.Header, secret []byte) {
	if err := f.Hooker.CheckEvent(h, kitBody, secret); err != nil {
		p.add("CheckEvent with the hook's secret = %v, want it accepted", err)
	}
}

func (p *problems) refuses(f HookFixture, h http.Header, secret []byte, what string) {
	err := f.Hooker.CheckEvent(h, kitBody, secret)
	if err == nil {
		p.add("CheckEvent with %s accepted the event, want it refused", what)
		return
	}
	p.secretFree("CheckEvent with "+what, err)
}

// secretFree reports an error that holds either of the kit's secrets.
func (p *problems) secretFree(what string, err error) {
	if err == nil {
		return
	}
	for _, s := range [][]byte{secretA, secretB} {
		if strings.Contains(err.Error(), string(s)) {
			p.add("%s: the error holds a secret", what)
		}
	}
}

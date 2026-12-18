package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/codehost/codehosttest"
	"github.com/mergepace/mergepace/internal/integration/sign"
)

const (
	hookAddr   = "https://mp.example/api/v1/hooks/bb"
	hookSecret = "whsec-0123456789abcdef-secret"
)

var hookPath = readBase + "/hooks"

// hookWrite is one add or fix the fake was sent.
type hookWrite struct {
	method, path string
	body         hookBody
}

// hooks is a repository's webhooks as the fake keeps them.
type hooks struct {
	f      *fake
	list   []hookJSON
	writes []hookWrite
	// writeStatus answers every add or fix with this status instead.
	writeStatus int
	// secrets is each webhook's secret by ID, as Bitbucket keeps it (and
	// never shows): what it signs that webhook's events with.
	secrets map[string]string
}

// hookFake starts a fake whose repository has the webhooks given, and an
// Adapter that knows the repository.
func hookFake(t *testing.T, list ...hookJSON) (*Adapter, *hooks, *syncBuffer) {
	t.Helper()
	h := &hooks{f: &fake{}, list: list}
	h.f.extra = h.serve
	a, logs := setup(t, h.f)
	known(t, a)
	return a, h, logs
}

// serve answers the hooks paths; it runs under f.mu.
func (h *hooks) serve(w http.ResponseWriter, r *http.Request) bool {
	switch {
	case r.URL.Path == hookPath && r.Method == http.MethodGet:
		vals := make([]map[string]any, 0, len(h.list))
		for _, x := range h.list {
			vals = append(vals, map[string]any{"uuid": x.UUID, "url": x.URL, "active": x.Active, "events": x.Events, "secret_set": x.SecretSet})
		}
		h.f.page(w, r, vals)
	case r.URL.Path == hookPath && r.Method == http.MethodPost,
		strings.HasPrefix(r.URL.Path, hookPath+"/") && r.Method == http.MethodPut:
		var b hookBody
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &b); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return true
		}
		h.writes = append(h.writes, hookWrite{r.Method, r.URL.Path, b})
		if h.writeStatus != 0 {
			w.WriteHeader(h.writeStatus)
			fmt.Fprintf(w, `{"error":{"message":"refused %s"}}`, b.Secret)
			return true
		}
		x := hookJSON{UUID: fmt.Sprintf("{00000000-0000-0000-0000-%012d}", len(h.list)+1), URL: b.URL, Active: b.Active, Events: b.Events, SecretSet: b.Secret != ""}
		if r.Method == http.MethodPut {
			id := strings.TrimPrefix(r.URL.Path, hookPath+"/")
			i := slices.IndexFunc(h.list, func(e hookJSON) bool { return e.UUID == id })
			if i < 0 {
				w.WriteHeader(http.StatusNotFound)
				return true
			}
			x.UUID = id
			h.list[i] = x
		} else {
			h.list = append(h.list, x)
		}
		if h.secrets == nil {
			h.secrets = map[string]string{}
		}
		h.secrets[x.UUID] = b.Secret
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]any{"uuid": x.UUID})
	default:
		return false
	}
	return true
}

func (h *hooks) snapshot() ([]hookJSON, []hookWrite) {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	return slices.Clone(h.list), slices.Clone(h.writes)
}

// deliver is what Bitbucket sends with body from each webhook at addr:
// one header set per webhook, signed with that webhook's own secret
// (unsigned when it has none).
func (h *hooks) deliver(addr string, body []byte) []http.Header {
	h.f.mu.Lock()
	defer h.f.mu.Unlock()
	var out []http.Header
	for _, x := range h.list {
		if x.URL != addr {
			continue
		}
		hd := http.Header{}
		if s, ok := h.secrets[x.UUID]; ok && x.SecretSet {
			hd.Set(SignatureHeader, sign.Sign([]byte(s), body))
		}
		out = append(out, hd)
	}
	return out
}

// atAddr counts the webhooks at Mergepace's address.
func atAddr(list []hookJSON) int {
	n := 0
	for _, x := range list {
		if x.URL == hookAddr {
			n++
		}
	}
	return n
}

// noHookSecret fails when the webhook secret or the token shows in an
// error or the log.
func noHookSecret(t *testing.T, logs *syncBuffer, err error) {
	t.Helper()
	noSecret(t, logs, err)
	seen := logs.String()
	if err != nil {
		seen += err.Error()
	}
	if strings.Contains(seen, hookSecret) {
		t.Errorf("the webhook secret shows in an error or the log: %q", seen)
	}
}

func complete(id, addr string) hookJSON {
	return hookJSON{UUID: id, URL: addr, Active: true, Events: slices.Clone(hookEvents), SecretSet: true}
}

func TestEnsureWebhookAddsOnceAndSignsWithItsSecret(t *testing.T) {
	t.Parallel()
	other := complete("{00000000-0000-0000-0000-00000000000a}", "https://ci.example/hook")
	a, h, logs := hookFake(t, other)
	added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
	noHookSecret(t, logs, err)
	if err != nil || !added {
		t.Fatalf("EnsureWebhook = %v, %v; want added", added, err)
	}
	list, writes := h.snapshot()
	if len(writes) != 1 || writes[0].method != http.MethodPost || writes[0].path != hookPath {
		t.Fatalf("writes = %+v, want one add", writes)
	}
	b := writes[0].body
	if !b.Active || b.URL != hookAddr || b.Secret != hookSecret || !slices.Equal(b.Events, hookEvents) {
		t.Errorf("added %+v", b)
	}
	if atAddr(list) != 1 || len(list) != 2 {
		t.Errorf("webhooks after = %+v", list)
	}

	// Asked again, the complete webhook is left alone: no write, no second.
	added, err = a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
	if err != nil || added {
		t.Fatalf("again: EnsureWebhook = %v, %v; want nothing to do", added, err)
	}
	if list, writes := h.snapshot(); len(writes) != 1 || atAddr(list) != 1 {
		t.Errorf("again: writes %d, webhooks at the address %d", len(writes), atAddr(list))
	}

	// What Bitbucket signs with the secret it was given is what CheckEvent
	// accepts with the secret Mergepace gave.
	payload := []byte(`{"pullrequest":{"id":7}}`)
	sent := http.Header{SignatureHeader: {sign.Sign([]byte(b.Secret), payload)}}
	if err := a.CheckEvent(sent, payload, []byte(hookSecret)); err != nil {
		t.Errorf("CheckEvent refused a body signed with the secret set: %v", err)
	}
	if err := a.CheckEvent(sent, payload, []byte(hookSecret+"x")); err == nil {
		t.Error("CheckEvent accepted another secret")
	}
}

func TestEnsureWebhookFixesInPlace(t *testing.T) {
	t.Parallel()
	const id = "{00000000-0000-0000-0000-0000000000f1}"
	missing := complete(id, hookAddr)
	missing.Events = []string{"repo:push", "issue:created"}
	inactive := complete(id, hookAddr)
	inactive.Active = false
	noSecretSet := complete(id, hookAddr)
	noSecretSet.SecretSet = false
	for name, x := range map[string]hookJSON{"missing an event": missing, "inactive": inactive, "no secret": noSecretSet} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			a, h, logs := hookFake(t, x)
			added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
			noHookSecret(t, logs, err)
			if err != nil || !added {
				t.Fatalf("EnsureWebhook = %v, %v; want fixed", added, err)
			}
			list, writes := h.snapshot()
			if len(writes) != 1 || writes[0].method != http.MethodPut || writes[0].path != hookPath+"/"+id {
				t.Fatalf("writes = %+v, want one fix of %s", writes, id)
			}
			b := writes[0].body
			if !b.Active || b.Secret != hookSecret || b.URL != hookAddr {
				t.Errorf("fixed with %+v", b)
			}
			for _, e := range append(slices.Clone(hookEvents), x.Events...) {
				if !slices.Contains(b.Events, e) {
					t.Errorf("event %q missing after the fix: %v", e, b.Events)
				}
			}
			if len(b.Events) != len(withEvents(x.Events)) {
				t.Errorf("events repeated: %v", b.Events)
			}
			if atAddr(list) != 1 || !list[0].complete() {
				t.Errorf("webhooks after = %+v", list)
			}
		})
	}
}

func TestEnsureWebhookNeverASecondAtOneAddress(t *testing.T) {
	t.Parallel()
	t.Run("a complete one among others is enough", func(t *testing.T) {
		t.Parallel()
		broken := complete("{00000000-0000-0000-0000-0000000000b1}", hookAddr)
		broken.Active = false
		a, h, _ := hookFake(t, broken, complete("{00000000-0000-0000-0000-0000000000b2}", hookAddr))
		added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
		if _, writes := h.snapshot(); err != nil || added || len(writes) != 0 {
			t.Errorf("EnsureWebhook = %v, %v with writes %+v; want nothing to do", added, err, writes)
		}
	})
	t.Run("one that can't be updated sends nothing", func(t *testing.T) {
		t.Parallel()
		for name, id := range map[string]string{"no ID": "", "not an ID": "hook-1", "ID with a path": "{00000000-0000-0000-0000-0000000000d1}/../x"} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				broken := complete(id, hookAddr)
				broken.Active = false
				a, h, logs := hookFake(t, complete("{00000000-0000-0000-0000-00000000000a}", "https://ci.example/hook"), broken)
				added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
				noHookSecret(t, logs, err)
				if !errors.Is(err, errHookUnfixable) || added {
					t.Errorf("EnsureWebhook = %v, %v; want errHookUnfixable", added, err)
				}
				if list, writes := h.snapshot(); len(writes) != 0 || atAddr(list) != 1 {
					t.Errorf("writes = %+v, webhooks at the address %d; want none sent, still one", writes, atAddr(list))
				}
			})
		}
		if msg := errHookUnfixable.Error(); !strings.Contains(msg, "remove it") || !strings.Contains(msg, "try again") {
			t.Errorf("errHookUnfixable doesn't say what to do: %v", msg)
		}
	})
	t.Run("an unusable one beside a fixable one is fixed", func(t *testing.T) {
		t.Parallel()
		const id = "{00000000-0000-0000-0000-0000000000e1}"
		broken := complete("hook-1", hookAddr)
		broken.Active = false
		fixable := complete(id, hookAddr)
		fixable.SecretSet = false
		a, h, _ := hookFake(t, broken, fixable)
		added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
		if _, writes := h.snapshot(); err != nil || !added || len(writes) != 1 || writes[0].method != http.MethodPut || writes[0].path != hookPath+"/"+id {
			t.Errorf("EnsureWebhook = %v, %v with writes %+v; want one fix of %s", added, err, writes, id)
		}
	})
	t.Run("a list longer than read adds nothing", func(t *testing.T) {
		t.Parallel()
		h := &hooks{f: &fake{maxItems: 2, pageLen: 1}}
		for i := range 4 {
			h.list = append(h.list, complete(fmt.Sprintf("{00000000-0000-0000-0000-%012d}", 100+i), fmt.Sprintf("https://ci.example/%d", i)))
		}
		h.f.extra = h.serve
		a, logs := setup(t, h.f)
		known(t, a)
		added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
		noHookSecret(t, logs, err)
		if !errors.Is(err, errTooManyHooks) || added {
			t.Errorf("EnsureWebhook = %v, %v; want errTooManyHooks", added, err)
		}
		if _, writes := h.snapshot(); len(writes) != 0 {
			t.Errorf("writes = %+v, want none", writes)
		}
	})
}

func TestEnsureWebhookRefusesBeforeAnyCall(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, repo, addr, secret string
		want                     error
	}{
		{"empty secret", repoUUID, hookAddr, "", ErrHookSecret},
		{"short secret", repoUUID, hookAddr, "short-secret", ErrHookSecret},
		{"secret with a space", repoUUID, hookAddr, "whsec 0123456789abcdef", ErrHookSecret},
		{"secret not text", repoUUID, hookAddr, "whsec-0123456789abcdef\xff", ErrHookSecret},
		{"long secret", repoUUID, hookAddr, strings.Repeat("s", maxSecret+1), ErrHookSecret},
		{"http address", repoUUID, "http://mp.example/hook", hookSecret, ErrHookURL},
		{"no host", repoUUID, "https:///hook", hookSecret, ErrHookURL},
		{"relative address", repoUUID, "/api/v1/hooks", hookSecret, ErrHookURL},
		{"address with a password", repoUUID, "https://u:p@mp.example/hook", hookSecret, ErrHookURL},
		{"empty address", repoUUID, "", hookSecret, ErrHookURL},
		{"unknown repository", "{33333333-3333-3333-3333-333333333333}", hookAddr, hookSecret, codehost.ErrNotFound},
		{"not an ID", "acme/app", hookAddr, hookSecret, codehost.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for _, replace := range []bool{false, true} {
				a, h, logs := hookFake(t)
				before := h.f.callCount()
				added, err := a.EnsureWebhook(context.Background(), tc.repo, tc.addr, []byte(tc.secret), replace)
				noHookSecret(t, logs, err)
				if !errors.Is(err, tc.want) || added {
					t.Errorf("replace %v: EnsureWebhook = %v, %v; want %v", replace, added, err, tc.want)
				}
				if tc.secret != "" && err != nil && strings.Contains(err.Error(), tc.secret) {
					t.Errorf("the secret shows in the error: %v", err)
				}
				if n := h.f.callCount(); n != before {
					t.Errorf("replace %v: %d calls made, want none", replace, n-before)
				}
			}
		})
	}
}

func TestEnsureWebhookRefusalsSayWhatToDo(t *testing.T) {
	t.Parallel()
	for _, st := range []int{http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound} {
		t.Run(fmt.Sprintf("list %d", st), func(t *testing.T) {
			t.Parallel()
			a, h, logs := hookFake(t)
			h.f.mu.Lock()
			h.f.status = map[string]int{hookPath: st}
			h.f.mu.Unlock()
			added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
			noHookSecret(t, logs, err)
			if !errors.Is(err, ErrHookDenied) || added {
				t.Errorf("EnsureWebhook = %v, %v; want ErrHookDenied", added, err)
			}
		})
		for name, list := range map[string][]hookJSON{"add": nil, "fix": {{UUID: "{00000000-0000-0000-0000-0000000000c1}", URL: hookAddr}}} {
			t.Run(fmt.Sprintf("%s %d", name, st), func(t *testing.T) {
				t.Parallel()
				a, h, logs := hookFake(t, list...)
				h.f.mu.Lock()
				h.writeStatus = st
				h.f.mu.Unlock()
				added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
				noHookSecret(t, logs, err)
				if !errors.Is(err, ErrHookDenied) || added {
					t.Errorf("EnsureWebhook = %v, %v; want ErrHookDenied", added, err)
				}
				if _, writes := h.snapshot(); len(writes) != 1 {
					t.Errorf("writes = %d, want the one refused (never sent again)", len(writes))
				}
			})
		}
	}
	if !strings.Contains(ErrHookDenied.Error(), "webhook") || !strings.Contains(ErrHookDenied.Error(), "try again") {
		t.Errorf("ErrHookDenied doesn't say what to do: %v", ErrHookDenied)
	}
}

func TestEnsureWebhookOtherFailuresAreNotSuccess(t *testing.T) {
	t.Parallel()
	a, h, logs := hookFake(t)
	h.f.mu.Lock()
	h.writeStatus = http.StatusInternalServerError
	h.f.mu.Unlock()
	added, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(hookSecret), false)
	noHookSecret(t, logs, err)
	if err == nil || added {
		t.Errorf("EnsureWebhook = %v, %v; want an error", added, err)
	}
	if _, writes := h.snapshot(); len(writes) != 1 {
		t.Errorf("an add was sent %d times, want once", len(writes))
	}
}

func TestHookerKit(t *testing.T) {
	t.Parallel()
	codehosttest.RunHooker(t, func(t *testing.T) codehosttest.HookFixture {
		a, h, _ := hookFake(t)
		return codehosttest.HookFixture{
			Hooker: a, RepoID: repoUUID, HookURL: hookAddr,
			Deliver: func(body []byte) []http.Header { return h.deliver(hookAddr, body) },
		}
	})
}

func TestEnsureWebhookReplace(t *testing.T) {
	t.Parallel()
	const id = "{00000000-0000-0000-0000-0000000000a1}"
	const newSecret = "whsec-fedcba9876543210-replaced"
	payload := []byte(`{"repository":{"uuid":"x"}}`)
	t.Run("a complete webhook is left alone without replace", func(t *testing.T) {
		t.Parallel()
		a, h, logs := hookFake(t, complete(id, hookAddr))
		wrote, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(newSecret), false)
		noHookSecret(t, logs, err)
		if _, writes := h.snapshot(); err != nil || wrote || len(writes) != 0 {
			t.Errorf("EnsureWebhook = %v, %v with writes %+v; want nothing written", wrote, err, writes)
		}
	})
	t.Run("a complete webhook is rewritten once with the new secret", func(t *testing.T) {
		t.Parallel()
		x := complete(id, hookAddr)
		x.Events = append(x.Events, "issue:created")
		a, h, logs := hookFake(t, x)
		wrote, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(newSecret), true)
		noHookSecret(t, logs, err)
		if strings.Contains(logs.String(), newSecret) {
			t.Errorf("the new secret shows in the log: %q", logs.String())
		}
		if err != nil || !wrote {
			t.Fatalf("EnsureWebhook = %v, %v; want written", wrote, err)
		}
		list, writes := h.snapshot()
		if len(writes) != 1 || writes[0].method != http.MethodPut || writes[0].path != hookPath+"/"+id {
			t.Fatalf("writes = %+v, want one rewrite of %s", writes, id)
		}
		if b := writes[0].body; b.Secret != newSecret || !b.Active || b.URL != hookAddr || !slices.Contains(b.Events, "issue:created") {
			t.Errorf("rewritten with %+v; want the new secret and the events kept", b)
		}
		if atAddr(list) != 1 {
			t.Errorf("webhooks at the address = %d, want one", atAddr(list))
		}
		sent := h.deliver(hookAddr, payload)
		if len(sent) != 1 || a.CheckEvent(sent[0], payload, []byte(newSecret)) != nil || a.CheckEvent(sent[0], payload, []byte(hookSecret)) == nil {
			t.Errorf("after the rewrite the webhook's events don't check with the new secret only")
		}
	})
	t.Run("with two at the address the complete one is rewritten, only it", func(t *testing.T) {
		t.Parallel()
		const other = "{00000000-0000-0000-0000-0000000000a2}"
		broken := complete(other, hookAddr)
		broken.Active = false
		a, h, _ := hookFake(t, broken, complete(id, hookAddr))
		wrote, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(newSecret), true)
		list, writes := h.snapshot()
		if err != nil || !wrote || len(writes) != 1 || writes[0].path != hookPath+"/"+id {
			t.Errorf("EnsureWebhook = %v, %v with writes %+v; want one rewrite of %s", wrote, err, writes, id)
		}
		if atAddr(list) != 2 {
			t.Errorf("webhooks at the address = %d, want still two (none added)", atAddr(list))
		}
	})
	t.Run("a complete one with no usable ID sends nothing", func(t *testing.T) {
		t.Parallel()
		a, h, logs := hookFake(t, complete("hook-1", hookAddr))
		wrote, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(newSecret), true)
		noHookSecret(t, logs, err)
		if _, writes := h.snapshot(); !errors.Is(err, errHookUnfixable) || wrote || len(writes) != 0 {
			t.Errorf("EnsureWebhook = %v, %v with writes %+v; want errHookUnfixable and nothing sent", wrote, err, writes)
		}
	})
	t.Run("a refused rewrite says what to do and holds no secret", func(t *testing.T) {
		t.Parallel()
		a, h, logs := hookFake(t, complete(id, hookAddr))
		h.f.mu.Lock()
		h.writeStatus = http.StatusForbidden
		h.f.mu.Unlock()
		wrote, err := a.EnsureWebhook(context.Background(), repoUUID, hookAddr, []byte(newSecret), true)
		noHookSecret(t, logs, err)
		if err != nil && strings.Contains(err.Error()+logs.String(), newSecret) {
			t.Errorf("the new secret shows in the error or the log: %v", err)
		}
		if !errors.Is(err, ErrHookDenied) || wrote {
			t.Errorf("EnsureWebhook = %v, %v; want ErrHookDenied", wrote, err)
		}
	})
}

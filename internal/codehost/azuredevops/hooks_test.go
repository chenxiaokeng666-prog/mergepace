package azuredevops

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
	"github.com/mergepace/mergepace/internal/codehost/codehosttest"
)

const (
	hookSecret = "mp-hook-secret-0123456789abcdef0123456789"
	hookAt     = "https://mergepace.example/hooks/azuredevops"
)

// hookFake is Azure DevOps's service hooks API for the tests: it keeps the
// subscriptions, masks their headers when it shows them back, and records
// every call.
type hookFake struct {
	mu      sync.Mutex
	subs    []subscriptionJSON
	headers map[string]string // each subscription's HTTP headers as sent
	calls   []string          // method and path of every call
	bodies  map[string][]string
	writes  int
	refuse  map[string]int // method → status to answer a write with
	query   int            // status to answer the query with, when set
	next    int
}

func newHookFake(subs ...subscriptionJSON) *hookFake {
	return &hookFake{subs: subs, headers: map[string]string{}, bodies: map[string][]string{}, refuse: map[string]int{}}
}

func (f *hookFake) handler(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := r.URL.EscapedPath()
	f.calls = append(f.calls, r.Method+" "+r.URL.String())
	b, _ := io.ReadAll(r.Body)
	f.bodies[r.Method] = append(f.bodies[r.Method], string(b))
	write := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}
	refuse := func(status int) {
		// The answer holds the token and the secret: neither may reach
		// an error.
		write(status, map[string]any{"message": "TF400813: refused for " + token + " " + hookSecret})
	}
	basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(":"+token))
	if a := r.Header.Get("Authorization"); a != "Bearer "+token && a != basic {
		w.WriteHeader(http.StatusNonAuthoritativeInfo)
		return
	}
	if r.URL.Query().Get("api-version") != "7.0" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	switch {
	case p == "/acme/_apis/git/repositories/"+repoID && r.Method == http.MethodGet:
		write(http.StatusOK, map[string]any{"id": strings.ToUpper(repoID), "name": "api",
			"project": map[string]any{"id": strings.ToUpper(projectID), "name": "Web App"}})
	case p == "/acme/_apis/git/repositories/"+hiddenID:
		refuse(http.StatusForbidden)
	case p == "/acme/_apis/hooks/subscriptionsquery" && r.Method == http.MethodPost:
		if f.query != 0 {
			refuse(f.query)
			return
		}
		var q struct {
			PublisherInputFilters []struct {
				Conditions []struct {
					InputID, InputValue string
				}
			}
		}
		_ = json.Unmarshal(b, &q)
		want := ""
		if len(q.PublisherInputFilters) == 1 && len(q.PublisherInputFilters[0].Conditions) == 1 &&
			q.PublisherInputFilters[0].Conditions[0].InputID == "repository" {
			want = q.PublisherInputFilters[0].Conditions[0].InputValue
		}
		var out []subscriptionJSON
		for _, s := range f.subs {
			if s.PublisherInputs["repository"] == want {
				out = append(out, s)
			}
		}
		write(http.StatusOK, map[string]any{"results": out})
	case (p == "/acme/_apis/hooks/subscriptions" && r.Method == http.MethodPost) ||
		(strings.HasPrefix(p, "/acme/_apis/hooks/subscriptions/") && r.Method == http.MethodPut):
		if s := f.refuse[r.Method]; s != 0 {
			refuse(s)
			return
		}
		var s subscriptionJSON
		if err := json.Unmarshal(b, &s); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		f.writes++
		if r.Method == http.MethodPost {
			f.next++
			s.ID = fmt.Sprintf("aaaaaaaa-0000-0000-0000-%012d", f.next)
		}
		f.headers[s.ID+"|"+s.EventType] = s.ConsumerInputs["httpHeaders"]
		s.ConsumerInputs["httpHeaders"] = TokenHeader + ": ********"
		if r.Method == http.MethodPost {
			f.subs = append(f.subs, s)
			write(http.StatusOK, s)
			return
		}
		id := strings.TrimPrefix(p, "/acme/_apis/hooks/subscriptions/")
		for i := range f.subs {
			if f.subs[i].ID == id {
				if s.ID != id {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				f.subs[i] = s
				write(http.StatusOK, s)
				return
			}
		}
		refuse(http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// hookAdapter is an adapter on a hook fake; its client logs to the buffer.
func hookAdapter(t *testing.T, f *hookFake) (*Adapter, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(f.handler))
	t.Cleanup(srv.Close)
	a := newAdapter(t, srv)
	var logs bytes.Buffer
	a.http.Log = slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return a, &logs
}

// sub is a subscription Mergepace added for event at addr, as Azure DevOps
// shows it back (headers masked, its own extra input set).
func sub(id, event, repo, addr, status string) subscriptionJSON {
	return subscriptionJSON{
		ID: id, Status: status, PublisherID: "tfs", EventType: event, ConsumerID: "webHooks", ConsumerActionID: "httpRequest",
		PublisherInputs: map[string]string{"projectId": projectID, "repository": repo, "tfsSubscriptionId": "x"},
		ConsumerInputs:  map[string]string{"url": addr, "httpHeaders": TokenHeader + ": ********", "resourceDetailsToSend": "all"},
	}
}

// headerOf reads a subscription's "HTTP headers" input as Azure DevOps
// sends it on each call: "Name: value" lines.
func headerOf(lines string) http.Header {
	h := http.Header{}
	for _, l := range strings.Split(lines, "\n") {
		k, v, ok := strings.Cut(l, ":")
		if ok {
			h.Add(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	return h
}

// oneEach fails unless the fake has exactly one subscription per event in
// hookEvents for the repository at hookAt.
func oneEach(t *testing.T, f *hookFake) {
	t.Helper()
	n := map[string]int{}
	for _, s := range f.subs {
		if s.PublisherInputs["repository"] == repoID && s.ConsumerInputs["url"] == hookAt {
			n[s.EventType]++
		}
	}
	for _, e := range hookEvents {
		if n[e] != 1 {
			t.Errorf("%d subscriptions for %s; want 1", n[e], e)
		}
	}
}

func TestEnsureWebhookAddsEachMissingOneThenLeavesThemAlone(t *testing.T) {
	t.Parallel()
	f := newHookFake()
	a, logs := hookAdapter(t, f)
	ctx := context.Background()
	added, err := a.ensureWebhooks(ctx, strings.ToUpper(repoID), hookAt, []byte(hookSecret), false)
	if err != nil || added != len(hookEvents) {
		t.Fatalf("EnsureWebhook = %d, %v; want %d, nil", added, err, len(hookEvents))
	}
	oneEach(t, f)
	for _, s := range f.subs {
		if s.Status != "enabled" || s.PublisherInputs["projectId"] != projectID || s.ConsumerInputs["resourceDetailsToSend"] != "all" {
			t.Errorf("subscription made = %+v", s)
		}
		if s.EventType == "build.complete" {
			t.Errorf("a build completed subscription was made: it can't be limited to one repository")
		}
		// The hook calls with the header it was given, and CheckEvent
		// takes that header with the secret it was given, and no other.
		h := headerOf(f.headers[s.ID+"|"+s.EventType])
		if err := noAdapter.CheckEvent(h, nil, []byte(hookSecret)); err != nil {
			t.Errorf("%s: CheckEvent on the hook's own header = %v", s.EventType, err)
		}
		if err := noAdapter.CheckEvent(h, nil, []byte(strings.ToUpper(hookSecret))); err == nil {
			t.Errorf("%s: CheckEvent took another secret", s.EventType)
		}
	}

	// Again: everything is complete, so nothing is written.
	writes := f.writes
	added, err = a.ensureWebhooks(ctx, repoID, hookAt, []byte(hookSecret), false)
	if err != nil || added != 0 || f.writes != writes {
		t.Errorf("second EnsureWebhook = %d, %v with %d more writes; want 0, nil, none", added, err, f.writes-writes)
	}
	oneEach(t, f)

	// The secret goes only in the writes' bodies: never in an address,
	// the query or the log.
	for _, c := range f.calls {
		if !strings.HasPrefix(c, "GET /acme/") && !strings.HasPrefix(c, "POST /acme/") && !strings.HasPrefix(c, "PUT /acme/") {
			t.Errorf("call %q is outside the organization's address", c)
		}
		if strings.Contains(c, hookSecret) {
			t.Errorf("call %q holds the secret", c)
		}
	}
	for _, q := range f.bodies[http.MethodGet] {
		if strings.Contains(q, hookSecret) {
			t.Error("a read sent the secret")
		}
	}
	if q := f.bodies[http.MethodPost][0]; strings.Contains(q, hookSecret) {
		t.Errorf("the query sent the secret: %s", q)
	}
	if strings.Contains(logs.String(), hookSecret) || strings.Contains(logs.String(), token) {
		t.Errorf("the log holds a secret: %s", logs)
	}
}

func TestEnsureWebhookFixesInPlaceAndNeverMakesASecond(t *testing.T) {
	t.Parallel()
	narrowed := sub("bbbbbbbb-0000-0000-0000-000000000003", "git.pullrequest.merged", repoID, hookAt, "enabled")
	narrowed.PublisherInputs["branch"] = "main"
	untrusted := sub("bbbbbbbb-0000-0000-0000-000000000005", "ms.vss-code.git-pullrequest-comment-event", repoID, hookAt, "enabled")
	untrusted.ConsumerInputs["acceptUntrustedCerts"] = "true"
	keep := sub("bbbbbbbb-0000-0000-0000-000000000004", "git.push", repoID, hookAt, "enabled")
	f := newHookFake(
		keep,
		sub("bbbbbbbb-0000-0000-0000-000000000001", "git.pullrequest.created", repoID, hookAt, "disabledByUser"),
		sub("bbbbbbbb-0000-0000-0000-000000000002", "git.pullrequest.updated", repoID, hookAt, "onProbation"),
		narrowed,
		untrusted,
		// Not Mergepace's at this address or for this repository: left
		// alone and never counted.
		sub("bbbbbbbb-0000-0000-0000-000000000006", "git.pullrequest.created", repoID, "https://elsewhere.example/hook", "enabled"),
		sub("bbbbbbbb-0000-0000-0000-000000000007", "git.pullrequest.updated", siteID, hookAt, "enabled"),
	)
	a, _ := hookAdapter(t, f)
	added, err := a.ensureWebhooks(context.Background(), repoID, hookAt, []byte(hookSecret), false)
	if err != nil || added != 4 {
		t.Fatalf("EnsureWebhook = %d, %v; want 4, nil", added, err)
	}
	if n := len(f.bodies[http.MethodPut]); n != 4 || len(f.bodies[http.MethodPost]) != 1 {
		t.Errorf("%d replaced, %d posts (query included); want 4 replaced and only the query", n, len(f.bodies[http.MethodPost]))
	}
	oneEach(t, f)
	for _, s := range f.subs {
		switch {
		case s.ID == keep.ID:
			if _, ok := f.headers[s.ID+"|"+s.EventType]; ok {
				t.Error("the complete subscription was written")
			}
		case s.PublisherInputs["repository"] == repoID && s.ConsumerInputs["url"] == hookAt:
			if !s.complete(projectID) {
				t.Errorf("%s not fixed: %+v", s.EventType, s)
			}
			if err := noAdapter.CheckEvent(headerOf(f.headers[s.ID+"|"+s.EventType]), nil, []byte(hookSecret)); err != nil {
				t.Errorf("%s fixed without the current secret: %v", s.EventType, err)
			}
		default:
			if s.Status != "enabled" || s.ConsumerInputs["httpHeaders"] != TokenHeader+": ********" {
				t.Errorf("another subscription was changed: %+v", s)
			}
		}
	}
}

func TestEnsureWebhookSendsNothingForBadInput(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, repo, addr, secret string
		want                     error
	}{
		{"empty secret", repoID, hookAt, "", errHookSecret},
		{"short secret", repoID, hookAt, hookSecret[:minSecret-1], errHookSecret},
		{"newline in the secret", repoID, hookAt, hookSecret + "\nX-Other: 1", errHookSecret},
		{"carriage return in the secret", repoID, hookAt, hookSecret + "\r", errHookSecret},
		{"space in the secret", repoID, hookAt, hookSecret + " x", errHookSecret},
		{"control character in the secret", repoID, hookAt, hookSecret + "\x00", errHookSecret},
		{"not ASCII", repoID, hookAt, hookSecret + "é", errHookSecret},
		{"plain http", repoID, "http://mergepace.example/hooks", hookSecret, errHookURL},
		{"no host", repoID, "https:///hooks", hookSecret, errHookURL},
		{"no address", repoID, "", hookSecret, errHookURL},
		{"user in the address", repoID, "https://me:pw@mergepace.example/hooks", hookSecret, errHookURL},
		{"newline in the address", repoID, hookAt + "\nX-Other: 1", hookSecret, errHookURL},
		{"fragment", repoID, hookAt + "#x", hookSecret, errHookURL},
		{"not a repository ID", "Web App/api", hookAt, hookSecret, codehost.ErrNotFound},
		{"a path in the ID", "../" + repoID, hookAt, hookSecret, codehost.ErrNotFound},
	} {
		f := newHookFake()
		a, _ := hookAdapter(t, f)
		added, err := a.ensureWebhooks(context.Background(), c.repo, c.addr, []byte(c.secret), false)
		if !errors.Is(err, c.want) || added != 0 {
			t.Errorf("%s: EnsureWebhook = %d, %v; want 0, %v", c.name, added, err, c.want)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s: sent %v; want nothing", c.name, f.calls)
		}
		if err != nil && (strings.Contains(err.Error(), hookSecret) || strings.Contains(err.Error(), token)) {
			t.Errorf("%s: error %q holds a secret", c.name, err)
		}
	}
}

func TestEnsureWebhookRefusalsSayWhatToDo(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		repo   string
		setup  func(f *hookFake)
		want   error
		writes int
	}{
		{"repository it can't read", hiddenID, nil, errHookGone, 0},
		{"query refused", repoID, func(f *hookFake) { f.query = http.StatusForbidden }, errHookNoGo, 0},
		{"query unauthorized", repoID, func(f *hookFake) { f.query = http.StatusUnauthorized }, errHookNoGo, 0},
		{"add refused", repoID, func(f *hookFake) { f.refuse[http.MethodPost] = http.StatusForbidden }, errHookNoGo, 0},
		{"fix refused", repoID, func(f *hookFake) {
			f.subs = []subscriptionJSON{sub("bbbbbbbb-0000-0000-0000-000000000001", hookEvents[0], repoID, hookAt, "disabledBySystem")}
			f.refuse[http.MethodPut] = http.StatusForbidden
		}, errHookNoGo, 0},
		{"fixed one gone", repoID, func(f *hookFake) {
			f.subs = []subscriptionJSON{sub("bbbbbbbb-0000-0000-0000-000000000001", hookEvents[0], repoID, hookAt, "disabledBySystem")}
			f.refuse[http.MethodPut] = http.StatusNotFound
		}, errHookGone, 0},
		{"one it can't fix", repoID, func(f *hookFake) {
			f.subs = []subscriptionJSON{sub("not-an-id", hookEvents[0], repoID, hookAt, "disabledByUser")}
		}, errAnswer, 0},
	} {
		f := newHookFake()
		if c.setup != nil {
			c.setup(f)
		}
		a, logs := hookAdapter(t, f)
		added, err := a.ensureWebhooks(context.Background(), c.repo, hookAt, []byte(hookSecret), false)
		if !errors.Is(err, c.want) || added != c.writes {
			t.Errorf("%s: EnsureWebhook = %d, %v; want %d, %v", c.name, added, err, c.writes, c.want)
			continue
		}
		if c.want != errAnswer && !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("%s: %v isn't ErrNotFound", c.name, err)
		}
		if s := err.Error() + logs.String(); strings.Contains(s, hookSecret) || strings.Contains(s, token) || strings.Contains(s, "TF400813") {
			t.Errorf("%s: error or log %q holds the answer or a secret", c.name, s)
		}
		if f.writes != 0 || len(f.subs) > 1 {
			t.Errorf("%s: %d writes, %d subscriptions after a refusal", c.name, f.writes, len(f.subs))
		}
	}
	for _, e := range []error{errHookSecret, errHookURL, errHookNoGo, errHookGone} {
		if !strings.Contains(e.Error(), ": ") {
			t.Errorf("%q doesn't say what to do", e)
		}
	}
}

// noAdapter is for CheckEvent, which reads nothing of the adapter.
var noAdapter *Adapter

// deliverEvent is the event type the kit's events stand for: Azure DevOps
// sends each event type from its own subscription.
const deliverEvent = "git.push"

// deliver is what the fake sends with an event of deliverEvent: one header
// set per enabled subscription for it on repoID at hookAt, with the
// headers it was last written with.
func (f *hookFake) deliver() []http.Header {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []http.Header
	for _, s := range f.subs {
		if s.EventType == deliverEvent && s.Status == "enabled" && s.PublisherInputs["repository"] == repoID && s.ConsumerInputs["url"] == hookAt {
			out = append(out, headerOf(f.headers[s.ID+"|"+s.EventType]))
		}
	}
	return out
}

func TestHooker(t *testing.T) {
	t.Parallel()
	codehosttest.RunHooker(t, func(t *testing.T) codehosttest.HookFixture {
		f := newHookFake()
		a, _ := hookAdapter(t, f)
		return codehosttest.HookFixture{Hooker: a, RepoID: repoID, HookURL: hookAt, Deliver: func([]byte) []http.Header { return f.deliver() }}
	})
}

func TestEnsureWebhookReplaceRewritesEachCompleteOneOnce(t *testing.T) {
	t.Parallel()
	const newSecret = "mp-hook-secret-NEW-9876543210fedcba98765"
	f := newHookFake()
	a, logs := hookAdapter(t, f)
	ctx := context.Background()
	if wrote, err := a.EnsureWebhook(ctx, repoID, hookAt, []byte(hookSecret), false); err != nil || !wrote {
		t.Fatalf("EnsureWebhook = %v, %v; want written", wrote, err)
	}
	checksWith := func(want, not string) {
		t.Helper()
		for _, s := range f.subs {
			h := headerOf(f.headers[s.ID+"|"+s.EventType])
			if err := noAdapter.CheckEvent(h, nil, []byte(want)); err != nil {
				t.Errorf("%s: an event doesn't check with the current secret: %v", s.EventType, err)
			}
			if noAdapter.CheckEvent(h, nil, []byte(not)) == nil {
				t.Errorf("%s: an event still checks with the other secret", s.EventType)
			}
		}
	}

	// Without replace, complete subscriptions are left alone, whatever the
	// secret: Azure DevOps never shows it back.
	writes := f.writes
	if wrote, err := a.EnsureWebhook(ctx, repoID, hookAt, []byte(newSecret), false); err != nil || wrote || f.writes != writes {
		t.Fatalf("EnsureWebhook without replace = %v, %v with %d writes; want nothing written", wrote, err, f.writes-writes)
	}
	checksWith(hookSecret, newSecret)

	// With replace, each is written once in place with the new secret.
	puts, posts := len(f.bodies[http.MethodPut]), len(f.bodies[http.MethodPost])
	if wrote, err := a.EnsureWebhook(ctx, repoID, hookAt, []byte(newSecret), true); err != nil || !wrote {
		t.Fatalf("EnsureWebhook with replace = %v, %v; want written", wrote, err)
	}
	if n := len(f.bodies[http.MethodPut]) - puts; n != len(hookEvents) || f.writes-writes != len(hookEvents) {
		t.Errorf("%d replaced in %d writes; want %d, once each", n, f.writes-writes, len(hookEvents))
	}
	if n := len(f.bodies[http.MethodPost]) - posts; n != 1 {
		t.Errorf("%d posts (the query included); want only the query: no subscription added", n)
	}
	oneEach(t, f)
	checksWith(newSecret, hookSecret)
	for _, s := range f.subs {
		if !s.complete(projectID) {
			t.Errorf("%s isn't complete after the replace: %+v", s.EventType, s)
		}
	}

	// And then it is left alone again.
	writes = f.writes
	if wrote, err := a.EnsureWebhook(ctx, repoID, hookAt, []byte(newSecret), false); err != nil || wrote || f.writes != writes {
		t.Errorf("EnsureWebhook after the replace = %v, %v with %d writes; want nothing written", wrote, err, f.writes-writes)
	}

	// A refused replace says what to do, with neither secret nor the token.
	f.refuse[http.MethodPut] = http.StatusForbidden
	wrote, err := a.EnsureWebhook(ctx, repoID, hookAt, []byte(hookSecret), true)
	if !errors.Is(err, errHookNoGo) || wrote {
		t.Errorf("refused replace = %v, %v; want errHookNoGo, nothing written", wrote, err)
	}
	for _, s := range []string{err.Error(), logs.String()} {
		for _, secret := range []string{hookSecret, newSecret, token, "TF400813"} {
			if strings.Contains(s, secret) {
				t.Errorf("an error or the log holds %q: %s", secret, s)
			}
		}
	}
	checksWith(newSecret, hookSecret)
}

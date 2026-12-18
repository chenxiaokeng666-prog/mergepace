package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
)

// Every way in that names an agent is news for its claims (#832): the
// connector's next_task, claim_task, can_merge and approve_pr, and the
// API's next, claim, can-merge and approve. Only the caller's own claims
// move; whatever happens after the checks (no task, no such pull request)
// doesn't matter. A call its checks refuse isn't news (#958): an API call
// naming an agent the key's maker doesn't own (apiAgentOwner), a call
// missing what it must send or sending it malformed, a start of the wrong
// role (roleOK, mcpRoleCheck) or a start key of the wrong role
// (roleAllows), or the server-wide access key approving on a server with the GitHub
// App. Each refused call is checked to be refused for the reason its name
// gives.
func TestEveryEntryPointIsNews(t *testing.T) {
	t.Parallel()

	octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
	const reviewerStartKey = "reviewer start key"
	for _, c := range []struct {
		name string
		// tool is a connector tool, called with args; path an API path,
		// sent body with the server-wide access key (or key).
		tool, path, body string
		// agent and holder make the claim the call should move; holder
		// reviewerStartKey is the holder of a reviewer's start key, which
		// then makes the API call.
		agent, holder string
		want          bool
		// noApp runs the server without the GitHub App, where the shared
		// token may approve.
		noApp bool
		// starts adds a builder start (s-00000000b1) and a reviewer start
		// (s-00000000a1).
		starts bool
		// refused is part of the refusal a refused call must give.
		refused string
	}{
		{"connector next_task", "next_task", "", `{"repo":"acme/app","agent":"b1"}`, "octo/b1", lease.AccountHolder(1), true, false, false, ""},
		{"connector claim_task", "claim_task", "", `{"repo":"acme/app","agent":"b1","task":"#7","paths":["z.go"]}`, "octo/b1", lease.AccountHolder(1), true, false, false, ""},
		{"connector can_merge", "can_merge", "", `{"repo":"acme/app","agent":"b1","pr":42}`, "octo/b1", lease.AccountHolder(1), true, false, false, ""},
		{"connector approve_pr", "approve_pr", "", `{"repo":"acme/app","agent":"b1","pr":42,"head":"abc123"}`, "octo/b1", lease.AccountHolder(1), true, false, false, ""},
		{"connector next_task from a builder start", "next_task", "", `{"repo":"acme/app","agent":"b-s-00000000b1"}`, "octo/b-s-00000000b1", lease.AccountHolder(1), true, false, true, ""},
		{"API next", "", "/api/v1/next", `{"repo":"acme/app","agent":"builder-1"}`, "builder-1", "shared", true, false, false, ""},
		{"API claim", "", "/api/v1/claim", `{"repo":"acme/app","agent":"builder-1","task":"#7","paths":["z.go"]}`, "builder-1", "shared", true, false, false, ""},
		{"API can-merge", "", "/api/v1/can-merge", `{"repo":"acme/app","agent":"builder-1","pr":42}`, "builder-1", "shared", true, false, false, ""},
		{"API approve", "", "/api/v1/approve", `{"repo":"acme/app","agent":"builder-1","pr":42,"head":"abc123"}`, "builder-1", "shared", true, true, false, ""},
		{"API can-merge with a reviewer's start key", "", "/api/v1/can-merge", `{"repo":"acme/app","agent":"r-x","pr":42}`, "r-x", reviewerStartKey, true, false, false, ""},
		// Refused by the checks, so not news.
		{"API naming another owner's agent", "", "/api/v1/next", `{"repo":"acme/app","agent":"someone/b1"}`, "someone/b1", "shared", false, false, false, "key's maker"},
		{"API claim without paths", "", "/api/v1/claim", `{"repo":"acme/app","agent":"builder-1","task":"#7"}`, "builder-1", "shared", false, false, false, `"paths"`},
		{"API can-merge without a pull request", "", "/api/v1/can-merge", `{"repo":"acme/app","agent":"builder-1"}`, "builder-1", "shared", false, false, false, `"pr"`},
		{"API approve with a bad head", "", "/api/v1/approve", `{"repo":"acme/app","agent":"builder-1","pr":42,"head":"not-a-sha"}`, "builder-1", "shared", false, true, false, `"head"`},
		{"API approve with the server-wide access key on the App", "", "/api/v1/approve", `{"repo":"acme/app","agent":"builder-1","pr":42,"head":"abc123"}`, "builder-1", "shared", false, false, false, "server-wide"},
		{"API next with a reviewer's start key", "", "/api/v1/next", `{"repo":"acme/app","agent":"r-x"}`, "r-x", reviewerStartKey, false, false, false, "reviewer's start key"},
		{"API claim with a reviewer's start key", "", "/api/v1/claim", `{"repo":"acme/app","agent":"r-x","task":"#7","paths":["z.go"]}`, "r-x", reviewerStartKey, false, false, false, "reviewer's start key"},
		{"API next from a reviewer start", "", "/api/v1/next", `{"repo":"acme/app","agent":"rev-s-00000000a1"}`, "rev-s-00000000a1", "shared", false, false, true, "can't take tasks"},
		{"API claim from a reviewer start", "", "/api/v1/claim", `{"repo":"acme/app","agent":"rev-s-00000000a1","task":"#7","paths":["z.go"]}`, "rev-s-00000000a1", "shared", false, false, true, "can't take tasks"},
		{"API approve from a builder start", "", "/api/v1/approve", `{"repo":"acme/app","agent":"b-s-00000000b1","pr":42,"head":"abc123"}`, "b-s-00000000b1", "shared", false, true, true, "can't approve"},
		{"connector claim_task without paths", "claim_task", "", `{"repo":"acme/app","agent":"b1","task":"#7"}`, "octo/b1", lease.AccountHolder(1), false, false, false, `"paths"`},
		{"connector can_merge without a pull request", "can_merge", "", `{"repo":"acme/app","agent":"b1"}`, "octo/b1", lease.AccountHolder(1), false, false, false, `"pr"`},
		{"connector approve_pr without a head", "approve_pr", "", `{"repo":"acme/app","agent":"b1","pr":42}`, "octo/b1", lease.AccountHolder(1), false, false, false, `"head"`},
		{"connector approve_pr with a bad head", "approve_pr", "", `{"repo":"acme/app","agent":"b1","pr":42,"head":"not-a-sha"}`, "octo/b1", lease.AccountHolder(1), false, false, false, `"head"`},
		{"connector next_task from a reviewer start", "next_task", "", `{"repo":"acme/app","agent":"rev-s-00000000a1"}`, "octo/rev-s-00000000a1", lease.AccountHolder(1), false, false, true, "can't take tasks"},
		{"connector claim_task from a reviewer start", "claim_task", "", `{"repo":"acme/app","agent":"rev-s-00000000a1","task":"#7","paths":["z.go"]}`, "octo/rev-s-00000000a1", lease.AccountHolder(1), false, false, true, "can't take tasks"},
		{"connector approve_pr from a builder start", "approve_pr", "", `{"repo":"acme/app","agent":"b-s-00000000b1","pr":42,"head":"abc123"}`, "octo/b-s-00000000b1", lease.AccountHolder(1), false, false, true, "can't approve"},
	} {
		t.Run(c.name, func(t *testing.T) {
			site, app := connectorApp(t, "write")
			app.APIToken = "secret"
			if c.noApp {
				app.App = nil
			}
			if c.starts {
				app.Launch.Store = roleStarts(time.Now().Add(-time.Minute))
			}
			key, holder := "secret", c.holder
			if holder == reviewerStartKey {
				now := time.Now()
				_, w, err := app.Tokens.MakeWorker([]string{"acme/app"}, agenttoken.RoleReviewer, "octo", 1, now)
				if err != nil {
					t.Fatal(err)
				}
				app.Issued.Add(w, now)
				stok, sc, err := app.Tokens.MakeStart(w, "acme/app", "s-00000000a1", now)
				if err != nil {
					t.Fatal(err)
				}
				app.Issued.Add(sc, now)
				key, holder = stok, "token:"+sc.Nonce
			}
			start := time.Now().Add(-30 * time.Minute)
			// Two claims: next hands back (and renews) one held task, so
			// only news moves the other.
			var claims []lease.Lease
			for i, task := range []string{"#6", "#5"} {
				l, err := app.Router.Leases.GrantBy("acme/app", c.agent, holder, task, []string{task[1:] + ".go"}, time.Hour, start.Add(time.Duration(i)*time.Second))
				if err != nil {
					t.Fatal(err)
				}
				claims = append(claims, l)
			}
			// refusal is the call's error, "" when it wasn't refused.
			var refusal string
			if c.tool != "" {
				var tool mcp.Tool
				for _, tl := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
					if tl.Name == c.tool {
						tool = tl
					}
				}
				if tool.Call == nil {
					t.Fatalf("no tool %s", c.tool)
				}
				if _, err := tool.Call(octo, json.RawMessage(c.body)); err != nil {
					refusal = err.Error()
				}
			} else if code, out := post(t, site.URL+c.path, key, c.body); code >= 400 && code < 500 {
				refusal = fmt.Sprint(out["error"])
			}
			if c.refused != "" && !strings.Contains(refusal, c.refused) {
				t.Fatalf("refusal %q, want one about %q", refusal, c.refused)
			}
			for _, l := range claims {
				got, _ := app.Router.Leases.Get(l.ID, time.Now())
				if moved := !got.LastSeen.Equal(l.LastSeen); moved != c.want {
					t.Fatalf("claim %s after the call: %+v, want news %v", l.Task, got, c.want)
				}
				if c.want && got.Expires.Sub(got.LastSeen) != routerTTL(t, app.Router, "acme/app") {
					t.Fatalf("claim %s lasts until %v after news at %v, want the claim length", l.Task, got.Expires, got.LastSeen)
				}
			}
		})
	}
}

// watchLookupWaits signals on the returned channel each time a caller
// starts waiting for a lookup in progress for key.
func watchLookupWaits(t *testing.T, key string) <-chan struct{} {
	t.Helper()
	ch := make(chan struct{}, 16)
	h := func(k string) {
		if k == key {
			ch <- struct{}{}
		}
	}
	lookupWaiting.Store(&h)
	t.Cleanup(func() { lookupWaiting.Store(nil) })
	return ch
}

// A caller waiting on another's permission lookup gets an answer even when
// that first caller's own context was cancelled or timed out: it tries once
// more itself (#787). Other errors are shared as they are, a slow GitHub's
// time limit too (the first caller's context still alive, #821).
func TestSharedLookupWaiterRetriesAfterCancel(t *testing.T) {
	_, f := connectorApp(t, "write")
	waits := watchLookupWaits(t, "k")
	for _, c := range []struct {
		name string
		// end ends the first caller's context (nil: it stays alive).
		end func(cancel context.CancelFunc)
		// timeout, when set, is the first caller's time limit: it runs out
		// while fn waits, and fn returns once it has.
		timeout time.Duration
		first   error
		want    string
		wantErr bool
	}{
		{"cancelled", func(cancel context.CancelFunc) { cancel() }, 0, context.Canceled, "admin", false},
		{"timed out", nil, 20 * time.Millisecond, nil, "admin", false},
		{"slow GitHub", nil, 0, fmt.Errorf("asking GitHub: %w", context.DeadlineExceeded), "", true},
		{"other error", nil, 0, errors.New("GitHub is down"), "", true},
	} {
		var ctx context.Context
		var cancel context.CancelFunc
		if c.timeout > 0 {
			ctx, cancel = context.WithTimeout(context.Background(), c.timeout)
		} else {
			ctx, cancel = context.WithCancel(context.Background())
		}
		var calls atomic.Int32
		started, release := make(chan struct{}), make(chan struct{})
		firstDone := make(chan struct{})
		go func() {
			defer close(firstDone)
			_, _ = f.sharedLookupCtx(ctx, "k", func() (string, error) {
				calls.Add(1)
				close(started)
				<-release
				if c.end != nil {
					c.end(cancel)
				}
				if c.timeout > 0 {
					<-ctx.Done() // the time limit ran out while fn ran
				}
				if c.first == nil {
					return "", ctx.Err()
				}
				return "", c.first
			})
		}()
		<-started // the first call is running before the waiter arrives
		type res struct {
			perm string
			err  error
		}
		got := make(chan res, 1)
		go func() {
			p, err := f.sharedLookupCtx(context.Background(), "k", func() (string, error) {
				calls.Add(1)
				return "admin", nil
			})
			got <- res{p, err}
		}()
		<-waits // the waiter is waiting
		close(release)
		r := <-got
		<-firstDone
		cancel()
		if r.perm != c.want || (r.err != nil) != c.wantErr {
			t.Fatalf("%s: waiter got %q, %v; want %q (error: %v)", c.name, r.perm, r.err, c.want, c.wantErr)
		}
		wantCalls := int32(2)
		if c.wantErr {
			wantCalls = 1
		}
		if n := calls.Load(); n != wantCalls {
			t.Fatalf("%s: %d calls, want %d", c.name, n, wantCalls)
		}
	}
}

// A waiter whose own context ends stops waiting at once and gets its
// context's error (so a write is refused); the lookup goes on for the
// others (#821).
func TestSharedLookupCancelledWaiterReturns(t *testing.T) {
	_, f := connectorApp(t, "write")
	waits := watchLookupWaits(t, "k")
	started, release := make(chan struct{}), make(chan struct{})
	firstDone := make(chan string, 1)
	go func() {
		p, _ := f.sharedLookupCtx(context.Background(), "k", func() (string, error) {
			close(started)
			<-release
			return "admin", nil
		})
		firstDone <- p
	}()
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	got := make(chan error, 1)
	go func() {
		_, err := f.sharedLookupCtx(ctx, "k", func() (string, error) {
			t.Error("the waiter ran its own lookup")
			return "", nil
		})
		got <- err
	}()
	<-waits
	cancel()
	select {
	case err := <-got:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled waiter got %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a cancelled waiter kept waiting for the lookup")
	}
	close(release)
	if p := <-firstDone; p != "admin" {
		t.Fatalf("first caller got %q", p)
	}
}

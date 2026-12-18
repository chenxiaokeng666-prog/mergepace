package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/mcp"
	"github.com/mergepace/mergepace/internal/oauth"
)

// #412: a connector session's claims record who made them (account:<id>),
// so an access key of the same login can't renew, release or take them
// over, and the session doesn't get a key's claim back under the same
// agent name. Only an admin acts on another holder's claim.
func TestConnectorClaimsBelongToTheSession(t *testing.T) {
	t.Parallel()

	type env struct {
		site *httptest.Server
		app  *Server
		octo context.Context
		tool func(name string, args map[string]any) (string, error)
		api  func(what, body string) (int, string)
		id   string // next_task's claim, octo/b1
	}
	// setup is a fresh server with one claim made by the session's next_task.
	setup := func(t *testing.T) *env {
		t.Helper()
		site, app := connectorApp(t, "write")
		e := &env{site: site, app: app, octo: context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})}
		tools := map[string]mcp.Tool{}
		for _, tool := range app.mcpTools(httptest.NewRequest("POST", "/mcp", nil)) {
			tools[tool.Name] = tool
		}
		e.tool = func(name string, args map[string]any) (string, error) {
			b, _ := json.Marshal(args)
			out, err := tools[name].Call(e.octo, b)
			if err != nil {
				return "", err
			}
			j, _ := json.Marshal(out)
			var got struct {
				Lease struct {
					ID string `json:"id"`
				} `json:"lease"`
			}
			json.Unmarshal(j, &got)
			return got.Lease.ID, nil
		}
		key, _, err := listed(t, app)(app.Tokens.Make("acme/app", "octo", time.Now()))
		if err != nil {
			t.Fatal(err)
		}
		e.api = func(what, body string) (int, string) {
			return call(t, "POST", site.URL+"/api/v1/"+what, key, body)
		}
		e.id, err = e.tool("next_task", map[string]any{"repo": "acme/app", "agent": "b1"})
		if err != nil || e.id == "" {
			t.Fatalf("next_task: %q %v", e.id, err)
		}
		return e
	}
	unchanged := func(t *testing.T, e *env, before lease.Lease) {
		t.Helper()
		if got, ok := e.app.Router.Leases.Get(before.ID, time.Now()); !ok || !got.Expires.Equal(before.Expires) || got.Holder != "account:1" {
			t.Fatalf("the session's claim changed: %+v", got)
		}
	}

	t.Run("next_task and claim_task claims are the session's", func(t *testing.T) {
		e := setup(t)
		l, ok := e.app.Router.Leases.Get(e.id, time.Now())
		if !ok || l.Agent != "octo/b1" || l.Holder != "account:1" {
			t.Fatalf("next_task's claim: %+v, want octo/b1 held by account:1", l)
		}
		own, err := e.tool("claim_task", map[string]any{"repo": "acme/app", "agent": "b2", "task": "fix-login", "paths": []any{"docs/login.md"}})
		if err != nil || own == "" {
			t.Fatalf("claim_task: %q %v", own, err)
		}
		if l, _ := e.app.Router.Leases.Get(own, time.Now()); l.Holder != "account:1" {
			t.Fatalf("claim_task's holder %q, want account:1", l.Holder)
		}
	})

	t.Run("an access key of the same login can't renew", func(t *testing.T) {
		e := setup(t)
		before, _ := e.app.Router.Leases.Get(e.id, time.Now())
		if code, body := e.api("renew", `{"lease_id":"`+e.id+`"}`); code != http.StatusNotFound {
			t.Fatalf("renew the session's claim with octo's key: %d %s", code, body)
		}
		unchanged(t, e, before)
	})

	t.Run("an access key of the same login can't release", func(t *testing.T) {
		e := setup(t)
		before, _ := e.app.Router.Leases.Get(e.id, time.Now())
		if code, body := e.api("release", `{"lease_id":"`+e.id+`"}`); code != http.StatusNotFound {
			t.Fatalf("release the session's claim with octo's key: %d %s", code, body)
		}
		unchanged(t, e, before)
	})

	t.Run("an access key can't take it over through next or claim", func(t *testing.T) {
		e := setup(t)
		before, _ := e.app.Router.Leases.Get(e.id, time.Now())
		if code, body := e.api("next", `{"repo":"acme/app","agent":"octo/b1"}`); code != http.StatusOK || strings.Contains(body, e.id) {
			t.Fatalf("next with octo's key under the session's name: %d %s", code, body)
		}
		if code, body := e.api("claim", `{"repo":"acme/app","agent":"octo/b1","task":"#6","paths":["web/index.html"]}`); code == http.StatusOK && strings.Contains(body, e.id) {
			t.Fatalf("claim of the session's task with octo's key: %d %s", code, body)
		}
		unchanged(t, e, before)
	})

	t.Run("the session renews and releases its own claims", func(t *testing.T) {
		e := setup(t)
		own, err := e.tool("claim_task", map[string]any{"repo": "acme/app", "agent": "b2", "task": "fix-login", "paths": []any{"docs/login.md"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.tool("renew_claim", map[string]any{"lease_id": e.id}); err != nil {
			t.Fatalf("renew own claim: %v", err)
		}
		for _, id := range []string{own, e.id} {
			if _, err := e.tool("release_claim", map[string]any{"lease_id": id}); err != nil {
				t.Fatalf("release own claim: %v", err)
			}
		}
	})

	t.Run("no_docs_needed closes a docs task, and only a docs task", func(t *testing.T) {
		e := setup(t)
		if e.app.Router.Events == nil {
			e.app.Router.Events = &events.Log{}
		}
		if _, err := e.tool("release_claim", map[string]any{"lease_id": e.id, "reason": "no_docs_needed", "why": "nothing to say"}); err == nil ||
			!strings.Contains(err.Error(), "Only a docs task") {
			t.Fatalf("no_docs_needed on an issue's claim: %v, want refused", err)
		}
		if _, ok := e.app.Router.Leases.Get(e.id, time.Now()); !ok {
			t.Fatal("a refused close gave the claim back")
		}
		if _, err := e.tool("release_claim", map[string]any{"lease_id": e.id, "reason": "done"}); err == nil {
			t.Fatal("an unknown reason was taken")
		}
		if _, err := e.tool("renew_claim", map[string]any{"lease_id": e.id, "why": "x"}); err == nil {
			t.Fatal("why without a reason was taken")
		}
		docs, err := e.tool("claim_task", map[string]any{"repo": "acme/app", "agent": "b5", "task": "mergepace:docs-40", "paths": []any{"docs/**"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := e.tool("release_claim", map[string]any{"lease_id": docs, "reason": "no_docs_needed"}); err == nil || !strings.Contains(err.Error(), "one line") {
			t.Fatalf("no why: %v, want refused", err)
		}
		if _, err := e.tool("release_claim", map[string]any{"lease_id": docs, "reason": "no_docs_needed", "why": "only tests changed"}); err != nil {
			t.Fatalf("close the docs task: %v", err)
		}
		if _, ok := e.app.Router.Leases.Get(docs, time.Now()); ok {
			t.Fatal("the docs task's claim is still held")
		}
		var closed []events.Event
		for _, ev := range e.app.Router.Events.KeptLonger("acme/app") {
			if ev.Kind == events.TaskClosed {
				closed = append(closed, ev)
			}
		}
		if len(closed) != 1 || closed[0].Task != "mergepace:docs-40" || closed[0].Detail != "no_docs_needed: only tests changed" {
			t.Fatalf("task_closed events = %+v", closed)
		}
	})

	t.Run("MCP next_task doesn't get a key's claim back", func(t *testing.T) {
		e := setup(t)
		code, body := e.api("claim", `{"repo":"acme/app","agent":"octo/b3","task":"hotfix","paths":["docs/x.md"]}`)
		var res struct {
			Lease struct {
				ID string `json:"id"`
			} `json:"lease"`
		}
		if err := json.Unmarshal([]byte(body), &res); err != nil || code != http.StatusOK || res.Lease.ID == "" {
			t.Fatalf("claim with octo's key: %d %s", code, body)
		}
		keyed := res.Lease.ID
		if got, err := e.tool("next_task", map[string]any{"repo": "acme/app", "agent": "b3"}); err == nil && got == keyed {
			t.Fatalf("next_task under octo/b3 got the key's claim %s back", keyed)
		}
		for _, name := range []string{"renew_claim", "release_claim"} {
			if _, err := e.tool(name, map[string]any{"lease_id": keyed}); err == nil || !strings.Contains(err.Error(), "No active claim with that ID") {
				t.Fatalf("%s on the key's claim: %v, want it to look missing", name, err)
			}
		}
		if _, ok := e.app.Router.Leases.Get(keyed, time.Now()); !ok {
			t.Fatal("the key's claim is gone")
		}
	})

	t.Run("a repository admin still can act on another holder's claim", func(t *testing.T) {
		octo := context.WithValue(context.Background(), mcpUserKey{}, &oauth.User{Login: "octo", ID: 1})
		_, admin := connectorApp(t, "admin")
		held, _ := admin.Router.Leases.GrantBy("acme/app", "octo/b4", "token:abc", "#9", nil, time.Hour, time.Now())
		if _, err := admin.mcpLeaseOp(mcpHolder(octo), json.RawMessage(`{"lease_id":"`+held.ID+`"}`), true); err != nil {
			t.Fatalf("admin release of another holder's claim: %v", err)
		}
	})
}

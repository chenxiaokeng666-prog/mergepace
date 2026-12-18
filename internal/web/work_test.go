package web

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
)

// #468: peek says whether the worker key's role has work; a start key's
// tier limits next_task; work/end ends a start key.
func TestWorkPeekTierAndEnd(t *testing.T) {
	t.Parallel()

	h := newDispatchHost(t)
	app := h.app
	app.Tokens, _ = agenttoken.NewSigner(testKey)
	srv := httptest.NewServer(app.Handler())
	t.Cleanup(srv.Close)
	now := app.Now()
	mk := func(role string) (string, agenttoken.Claims) {
		tok, c, _ := app.Tokens.MakeWorker([]string{"acme/app"}, role, "", 0, now)
		app.Issued.Add(c, now)
		return tok, c
	}
	builder, _ := mk("builder")
	reviewer, _ := mk("reviewer")
	peek := func(tok, tier string) map[string]any {
		st, out := post(t, srv.URL+"/api/v1/work/peek", tok, `{"repo":"acme/app","tier":"`+tier+`"}`)
		if st != http.StatusOK {
			t.Fatalf("peek: %d %v", st, out)
		}
		return out
	}
	if out := peek(builder, "standard"); out["work"] != false {
		t.Fatalf("quiet repository: %v", out)
	}
	h.set(func() {
		h.issues = []string{`{"number":7,"title":"Change logins","body":"Paths: internal/auth/login.go","html_url":"https://x/7"}`}
	})
	if out := peek(builder, "standard"); out["work"] != false {
		t.Fatalf("a strong task offered to a standard worker: %v", out)
	}
	if out := peek(builder, "strong"); out["work"] != true {
		t.Fatalf("a strong task not offered to a strong worker: %v", out)
	}
	// A standard start key's next_task doesn't hand out the strong task.
	_, out := post(t, srv.URL+"/api/v1/work/start-key", builder, `{"repo":"acme/app","tier":"standard"}`)
	sk := out["token"].(string)
	if st, out := post(t, srv.URL+"/api/v1/next", sk, `{"repo":"acme/app","agent":"w-1"}`); st != http.StatusOK || out["status"] == "assigned" {
		t.Fatalf("standard start key got the strong task: %d %v", st, out)
	}
	// Another worker key can't end it; its own can.
	post(t, srv.URL+"/api/v1/work/end", reviewer, `{"token":"`+sk+`"}`)
	if st, _ := post(t, srv.URL+"/api/v1/next", sk, `{"repo":"acme/app","agent":"w-1"}`); st != http.StatusOK {
		t.Fatalf("another worker ended the start key: %d", st)
	}
	post(t, srv.URL+"/api/v1/work/end", builder, `{"token":"`+sk+`"}`)
	if st, _ := post(t, srv.URL+"/api/v1/next", sk, `{"repo":"acme/app","agent":"w-1"}`); st != http.StatusUnauthorized {
		t.Fatalf("start key after work/end: %d", st)
	}
	// Reviewers: pull requests waiting for review.
	h.set(func() { h.pulls = []string{agentPull(1, "h1", -60*60*1e9)} })
	app.keepAnswer(answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, false))
	if out := peek(reviewer, "standard"); out["work"] != true || len(out["prs"].([]any)) != 1 {
		t.Fatalf("reviewer peek: %v", out)
	}
	// A repository outside the key looks unknown.
	if st, _ := post(t, srv.URL+"/api/v1/work/peek", builder, `{"repo":"acme/other"}`); st != http.StatusNotFound {
		t.Fatalf("peek outside the key: %d", st)
	}
	// An access key can't peek.
	tok, c, _ := app.Tokens.Make("acme/app", "", now)
	app.Issued.Add(c, now)
	if st, _ := post(t, srv.URL+"/api/v1/work/peek", tok, `{"repo":"acme/app"}`); st != http.StatusForbidden {
		t.Fatalf("access key peeking: %d", st)
	}
}

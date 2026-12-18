package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/prompts"
)

// offeredStart runs one start Mergepace offers this worker (wait, ack),
// with start_info answering info ("" answers 404), and returns the calls
// made and the agent's task text ("" when no agent ran).
func offeredStart(t *testing.T, role, ack, info, next string) (calls []string, stdin string) {
	t.Helper()
	f := &fakeWork{auth: map[string]string{}, info: info, next: next}
	h := f.handler(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/work/wait":
			f.mu.Lock()
			f.calls = append(f.calls, r.URL.Path)
			f.mu.Unlock()
			io.WriteString(w, `{"start":{"start_id":"s-0000abcd","repo":"acme/app","role":"`+role+`","tier":"standard"}}`)
		case "/api/v1/work/ack":
			f.mu.Lock()
			f.calls = append(f.calls, r.URL.Path)
			f.mu.Unlock()
			io.WriteString(w, ack)
		default:
			if strings.HasPrefix(r.URL.Path, "/api/v1/starts/") && (r.URL.Query().Get("repo") != "acme/app" || r.Header.Get("Authorization") != "Bearer mpt_START") {
				t.Errorf("start_info asked with %q, repo %q", r.Header.Get("Authorization"), r.URL.Query().Get("repo"))
			}
			h.ServeHTTP(w, r)
		}
	}))
	defer srv.Close()
	w := newTestWorker(f, srv, role, func(_ context.Context, _, _ []string, in string, _ io.Writer) error { stdin = in; return nil })
	if err := w.waitOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...), stdin
}

func infoJSON(rule string, pr int, roleText string) string {
	b, _ := json.Marshal(map[string]any{"start_id": "s-0000abcd", "repo": "acme/app", "role": "builder",
		"why": map[string]any{"rule": rule, "pr": pr}, "role_text": roleText})
	return string(b)
}

// Each reason a builder is started for leads its agent to that work: a
// start for a pull request runs the agent with the reason and the pull
// request and takes no new task; new work and fix main take the task
// first and hand it over, body and done-when included; a test runs
// nothing. The agent gets the role text start_info serves.
func TestWorkBuilderFollowsWhyItWasStarted(t *testing.T) {
	served := prompts.Builder("acme/app", "")
	ack := `{"token":"mpt_START","start_id":"s-0000abcd","tier":"standard","pr":12,"reason":"Mergepace started you: a review asked for changes on pull request #12 in acme/app. Fix what it found."}`
	for _, rule := range []string{"merge", "changes", "ci_failing", "conflict"} {
		calls, stdin := offeredStart(t, "builder", ack, infoJSON(rule, 12, served), "")
		if strings.Contains(strings.Join(calls, " "), "/api/v1/next") {
			t.Errorf("%s: the worker took new work: %v", rule, calls)
		}
		if !strings.HasPrefix(stdin, served+"\n\n") {
			t.Errorf("%s: the agent's text doesn't start with start_info's role text:\n%s", rule, stdin)
		}
		for _, want := range []string{"why.rule is " + rule + ", why.pr is 12 (pull request #12)", "Fix what it found.", "Your agent name is w-s-0000abcd", "Start ID: s-0000abcd"} {
			if !strings.Contains(stdin, want) {
				t.Errorf("%s: the agent's text doesn't say %q:\n%s", rule, want, stdin)
			}
		}
	}

	fixMain := `{"status":"assigned","instructions":"Renew your claim every 40 minutes.","task":{"ref":"mergepace:fix-main","title":"Fix main","url":"","paths":["**"],"source_name":"mergepace","body":"Tests fail on main: TestThing.","done_when":"main is green."},"lease":{"id":"L1","expires":"2099-01-01T00:00:00Z"}}`
	for _, rule := range []string{"new_work", "fix_main"} {
		calls, stdin := offeredStart(t, "builder", `{"token":"mpt_START","start_id":"s-0000abcd","tier":"standard"}`, infoJSON(rule, 0, served), fixMain)
		if got := strings.Join(calls, " "); got != "/api/v1/work/wait /api/v1/work/ack /api/v1/starts/s-0000abcd /api/v1/next /api/v1/work/git /api/v1/work/end" {
			t.Errorf("%s: calls %s", rule, got)
		}
		for _, want := range []string{served + "\n\n", "why.rule is " + rule + ".", "task mergepace:fix-main", "claim ID L1", "start at step 4",
			"Mergepace's instructions: Renew your claim every 40 minutes.", "--- task text from mergepace ---", "Tests fail on main: TestThing.", "Done when: main is green."} {
			if !strings.Contains(stdin, want) {
				t.Errorf("%s: the agent's text doesn't say %q:\n%s", rule, want, stdin)
			}
		}
	}

	calls, stdin := offeredStart(t, "builder", `{"token":"mpt_START","start_id":"s-0000abcd","tier":"standard"}`, infoJSON("test", 0, served), "")
	if stdin != "" || strings.Join(calls, " ") != "/api/v1/work/wait /api/v1/work/ack /api/v1/starts/s-0000abcd /api/v1/work/end" {
		t.Errorf("test start: ran %q, calls %v", stdin, calls)
	}
}

// When start_info can't answer (an older server), the worker gives the same
// role text from internal/prompts and goes by the ack: a start for a pull
// request takes no new task.
func TestWorkWithoutStartInfo(t *testing.T) {
	ack := `{"token":"mpt_START","start_id":"s-0000abcd","tier":"standard","pr":12,"reason":"Mergepace started you: CI is failing on pull request #12 in acme/app. Fix it."}`
	calls, stdin := offeredStart(t, "builder", ack, "", "")
	if strings.Contains(strings.Join(calls, " "), "/api/v1/next") {
		t.Fatalf("the worker took new work: %v", calls)
	}
	if !strings.HasPrefix(stdin, prompts.Builder("acme/app", "")+"\n\nMergepace started you: CI is failing on pull request #12 in acme/app. Fix it.\n") ||
		!strings.Contains(stdin, "why.rule is not known: go by the sentence above, why.pr is 12") {
		t.Fatalf("stdin:\n%s", stdin)
	}
	// The ack's rule says why without start_info.
	ack = `{"token":"mpt_START","start_id":"s-0000abcd","tier":"standard","pr":12,"rule":"conflict"}`
	calls, stdin = offeredStart(t, "builder", ack, "", "")
	if strings.Contains(strings.Join(calls, " "), "/api/v1/next") || !strings.Contains(stdin, "why.rule is conflict") {
		t.Fatalf("ack with a rule: calls %v, stdin:\n%s", calls, stdin)
	}
	calls, stdin = offeredStart(t, "reviewer", `{"token":"mpt_START","start_id":"s-0000abcd","tier":"standard","pr":5}`, "", "")
	if strings.Contains(strings.Join(calls, " "), "/api/v1/next") || !strings.HasPrefix(stdin, prompts.Reviewer("acme/app")+"\n\n") || !strings.Contains(stdin, "why.pr is 5") {
		t.Fatalf("reviewer: calls %v, stdin:\n%s", calls, stdin)
	}
}

// A worker with a worker key doesn't give the run's task back itself:
// ending the start does, after Mergepace saved a branch the run pushed
// without handing it back (#6510), so a release that would fail can't
// lose that branch.
func TestWorkEndingTheStartGivesTheTaskBack(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusUnauthorized, http.StatusInternalServerError} {
		f := &fakeWork{auth: map[string]string{}, work: true, status: map[string]int{"/api/v1/release": code}}
		srv := httptest.NewServer(f.handler(t))
		w := newTestWorker(f, srv, "builder", func(context.Context, []string, []string, string, io.Writer) error { return nil })
		if err := w.pass(context.Background()); err != nil {
			t.Errorf("release would answer %d: %v", code, err)
		}
		calls := strings.Join(f.calls, " ")
		if strings.Contains(calls, "/api/v1/release") || !strings.HasSuffix(calls, "/api/v1/work/end") {
			t.Errorf("calls %s: want the start ended, no release", calls)
		}
		srv.Close()
	}
}

// A renewal that finds the claim gone (404: the agent gave it back) stops
// renewing and says so, so the worker doesn't give it back again.
func TestRenewFindsTheClaimGivenBack(t *testing.T) {
	f := &fakeWork{auth: map[string]string{}, status: map[string]int{"/api/v1/renew": http.StatusNotFound}}
	h := f.handler(t)
	var renewals atomic.Int32
	var working atomic.Bool                                               // the fake answers renewals from now on
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute) // a safety net
	defer cancel()
	ctx2, stop := context.WithTimeout(context.Background(), time.Minute)
	defer stop()
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(rw, r)
		// The run ends once a working renewal has been answered three times.
		if r.URL.Path == "/api/v1/renew" && working.Load() && renewals.Add(1) >= 3 {
			stop()
		}
	}))
	defer srv.Close()
	w := newTestWorker(f, srv, "builder", nil)
	if !w.renew(ctx, "mpt_START", "L1", 10*time.Millisecond) {
		t.Fatal("renew didn't report the claim given back")
	}
	if n := strings.Count(strings.Join(f.calls, " "), "/api/v1/renew"); n != 1 {
		t.Fatalf("renewed %d times after the claim was gone: %v", n, f.calls)
	}
	// A renewal that works keeps renewing until the run ends.
	f.status = nil
	working.Store(true)
	if w.renew(ctx2, "mpt_START", "L1", 10*time.Millisecond) {
		t.Fatal("renew reported a held claim given back")
	}
}

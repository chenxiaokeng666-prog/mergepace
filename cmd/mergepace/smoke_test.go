package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type smokeBuf struct {
	mu    sync.Mutex
	b     bytes.Buffer
	wrote chan struct{} // closed and made again at each write, so a reader wakes for it
}

func (s *smokeBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote != nil {
		close(s.wrote)
		s.wrote = nil
	}
	return s.b.Write(p)
}

// nextWrite is a channel that closes at the next write.
func (s *smokeBuf) nextWrite() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrote == nil {
		s.wrote = make(chan struct{})
	}
	return s.wrote
}

func (s *smokeBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fakeSmokeServer plays the server's connector sign-in, launcher Test and
// /mcp tools. noKey: start_info gives no approval_key (what a server
// without its CI sign-in store does); noCount: can_merge never changes.
func fakeSmokeServer(t *testing.T, noKey, noCount bool) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	approved := false
	var mu sync.Mutex
	mux := http.NewServeMux()
	mux.HandleFunc("GET /.well-known/oauth-authorization-server", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"issuer": srv.URL, "authorization_endpoint": srv.URL + "/oauth/authorize",
			"token_endpoint": srv.URL + "/oauth/token", "registration_endpoint": srv.URL + "/oauth/register"})
	})
	mux.HandleFunc("POST /oauth/register", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		json.NewEncoder(w).Encode(map[string]string{"client_id": "c1"})
	})
	mux.HandleFunc("GET /oauth/authorize", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("code_challenge_method") != "S256" || q.Get("client_id") != "c1" {
			http.Error(w, "bad", 400)
			return
		}
		http.Redirect(w, r, q.Get("redirect_uri")+"?code=the-code&state="+url.QueryEscape(q.Get("state")), http.StatusFound)
	})
	mux.HandleFunc("POST /oauth/token", func(w http.ResponseWriter, r *http.Request) {
		r.ParseForm()
		if r.PostForm.Get("code") != "the-code" || r.PostForm.Get("code_verifier") == "" {
			http.Error(w, "bad", 400)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"access_token": "conn-token"})
	})
	mux.HandleFunc("GET /api/v1/launchers", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer server-key" {
			http.Error(w, "no", 401)
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"launchers": []map[string]any{
			{"id": "l-aaaaaaaaaaaa", "roles": []string{"reviewer"}, "runs_as": "bot"},
			{"id": "l-bbbbbbbbbbbb", "roles": []string{"builder"}, "runs_as": "bot"},
		}})
	})
	mux.HandleFunc("POST /api/v1/launchers/{id}/test", func(w http.ResponseWriter, r *http.Request) {
		var req map[string]string
		json.NewDecoder(r.Body).Decode(&req)
		if r.PathValue("id") != "l-aaaaaaaaaaaa" || req["role"] != "reviewer" || req["repo"] != "acme/app" {
			http.Error(w, "bad", 400)
			return
		}
		json.NewEncoder(w).Encode(map[string]string{"start_id": "s-00000000b1", "result": "sent"})
	})
	mux.HandleFunc("POST /mcp", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer conn-token" {
			http.Error(w, "no", 401)
			return
		}
		var req struct {
			Params struct {
				Name string         `json:"name"`
				Args map[string]any `json:"arguments"`
			} `json:"params"`
		}
		json.NewDecoder(r.Body).Decode(&req)
		var out any
		mu.Lock()
		defer mu.Unlock()
		switch req.Params.Name {
		case "start_info":
			ans := map[string]any{"role": "reviewer"}
			if !noKey {
				ans["approval_key"] = "key-secret"
			}
			out = ans
		case "can_merge":
			needs := "Waiting for a review of this commit."
			if approved && !noCount {
				needs = ""
			}
			out = map[string]any{"head": strings.Repeat("a", 40), "allowed": needs == "", "needs": needs}
		case "approve_pr":
			if req.Params.Args["key"] != "key-secret" || req.Params.Args["head"] != strings.Repeat("a", 40) {
				out = map[string]any{"status": "not_counted", "message": "no key"}
				break
			}
			approved = true
			out = map[string]any{"status": "approved"}
		}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"isError": false, "structuredContent": out}})
	})
	srv = httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// runFakeSmoke runs the command against srv, with a "browser" that opens
// the link the command prints.
func runFakeSmoke(t *testing.T, srv *httptest.Server) (string, error) {
	t.Helper()
	u, _ := url.Parse(srv.URL)
	out := &smokeBuf{}
	m := &smoker{server: u, key: "server-key", repo: "acme/app", pr: 7, out: out, wait: 10 * time.Second,
		client: &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		listen: func() (net.Listener, error) { return net.Listen("tcp", "127.0.0.1:0") }}
	done := make(chan struct{})
	t.Cleanup(func() { <-done })
	go func() {
		defer close(done)
		for {
			next := out.nextWrite() // taken before the look, so a write in between isn't missed
			for _, l := range strings.Split(out.String(), "\n") {
				if strings.HasPrefix(l, srv.URL+"/oauth/authorize") {
					resp, err := http.Get(l)
					if err == nil {
						resp.Body.Close()
					}
					return
				}
			}
			select {
			case <-next:
			case <-t.Context().Done():
				return
			}
		}
	}()
	err := m.run(context.Background())
	return out.String(), err
}

func TestSmokePassesThroughTheConnectorSignIn(t *testing.T) {
	t.Parallel()
	out, err := runFakeSmoke(t, fakeSmokeServer(t, false, false))
	if err != nil {
		t.Fatalf("smoke failed: %v\n%s", err, out)
	}
	for _, step := range []string{"ok    sign in", "ok    launcher", "ok    start", "ok    approval key", "ok    approve", "ok    can_merge"} {
		if !strings.Contains(out, step) {
			t.Errorf("no %q line in:\n%s", step, out)
		}
	}
	if strings.Contains(out, "key-secret") || strings.Contains(out, "conn-token") {
		t.Errorf("a secret was printed:\n%s", out)
	}
}

func TestSmokeNamesTheStepWhenThereIsNoApprovalKey(t *testing.T) {
	t.Parallel()
	_, err := runFakeSmoke(t, fakeSmokeServer(t, true, false))
	se, ok := err.(*smokeStepError)
	if !ok || se.Step != "approval key" || !strings.Contains(se.Msg, "no approval_key") {
		t.Fatalf("want a failed approval key step, got %v", err)
	}
}

func TestSmokeFailsWhenCanMergeDoesNotCountTheApproval(t *testing.T) {
	t.Parallel()
	_, err := runFakeSmoke(t, fakeSmokeServer(t, false, true))
	if se, ok := err.(*smokeStepError); !ok || se.Step != "can_merge" {
		t.Fatalf("want a failed can_merge step, got %v", err)
	}
}

func TestSmokeNeedsARepoAndPullRequest(t *testing.T) {
	t.Setenv("MERGEPACE_URL", "http://127.0.0.1:1")
	t.Setenv("MERGEPACE_TOKEN", "k")
	t.Setenv("MERGEPACE_REPO", "")
	if code, err := runSmoke(nil); code != 2 || err == nil || !strings.Contains(err.Error(), "--repo") {
		t.Fatalf("no repo: %d %v", code, err)
	}
	if code, err := runSmoke([]string{"--repo", "acme/app"}); code != 2 || err == nil || !strings.Contains(err.Error(), "--pr") {
		t.Fatalf("no pr: %d %v", code, err)
	}
}

// A draft test pull request is named as a draft, with what to do, not
// reported as an approval that wasn't counted.
func TestSmokeNamesADraftPullRequest(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		out := map[string]any{"head": strings.Repeat("a", 40), "allowed": false, "needs": "Mark the pull request ready for review."}
		json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": 1, "result": map[string]any{"isError": false, "structuredContent": out}})
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	m := &smoker{server: u, token: "t", repo: "acme/app", pr: 7, out: &smokeBuf{}, client: srv.Client()}
	_, _, err := m.canMerge(context.Background(), "", "can_merge before")
	if err == nil || !strings.Contains(err.Error(), "#7 is a draft: mark it ready for review, or pick another pull request") {
		t.Fatalf("got %v, want it to name the draft", err)
	}
}

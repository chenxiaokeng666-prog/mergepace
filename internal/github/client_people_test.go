package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// UserID tells an account GitHub doesn't have (404) from one it has, and
// from a GitHub it can't read.
func TestUserID(t *testing.T) {
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/octo":
			w.Write([]byte(`{"login":"octo","id":7}`))
		case "/users/down":
			http.Error(w, "oops", http.StatusBadGateway)
		default:
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv)}
	if id, err := c.UserID(context.Background(), "octo"); err != nil || id != 7 {
		t.Fatalf("octo: %d %v, want 7", id, err)
	}
	if _, err := c.UserID(context.Background(), "ghost"); !errors.Is(err, ErrNoSuchAccount) {
		t.Fatalf("ghost: %v, want ErrNoSuchAccount", err)
	}
	if _, err := c.UserID(context.Background(), "down"); err == nil || errors.Is(err, ErrNoSuchAccount) {
		t.Fatalf("down: %v, want another error", err)
	}
}

// #2904: a pull request's author is a person's account only when the
// host says so; a bot, an app or an unknown type isn't.
func TestAuthorIsPerson(t *testing.T) {
	t.Parallel()
	for typ, want := range map[string]bool{"User": true, "Organization": true, "Bot": false, "": false} {
		var p PullRequest
		if err := json.Unmarshal([]byte(`{"number":1,"user":{"login":"alex","type":"`+typ+`"}}`), &p); err != nil {
			t.Fatal(err)
		}
		if got := p.AuthorIsPerson(); got != want {
			t.Errorf("type %q: %v, want %v", typ, got, want)
		}
	}
	if (PullRequest{}).AuthorIsPerson() {
		t.Error("no author counts as a person")
	}
}

// #3943: with the installation's limit used up, a read for a signed-in
// person is made with their own token and answers; their calls count apart
// from the installation's; writes and access reads stay the installation's
// (a merge is refused by the installation's limit as before); a repository
// the person can't read, or one the installation doesn't reach, gets the
// installation's answer, never the person's.
func TestPersonReads(t *testing.T) {
	t.Parallel()

	var limited atomic.Bool
	var mu sync.Mutex
	var seen []string // "METHOD path token"
	var reset atomic.Int64
	reset.Store(time.Now().Add(time.Hour).Unix())
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path+" "+tok)
		mu.Unlock()
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(reset.Load()))
		if tok == "ghs_t" && limited.Load() {
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
			return
		}
		w.Header().Set("X-RateLimit-Remaining", "4000")
		switch {
		case r.URL.Path == "/repos/acme/app" && tok == "ghu_p":
			if r.Header.Get("If-None-Match") == `"e1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"e1"`)
			io.WriteString(w, `{"full_name":"acme/app","default_branch":"main"}`)
		case r.URL.Path == "/repos/acme/hidden" && tok == "ghu_p":
			http.NotFound(w, r)
		case strings.HasSuffix(r.URL.Path, "/permission"):
			io.WriteString(w, `{"permission":"read","user":{"id":5}}`)
		case r.Method == http.MethodGet:
			io.WriteString(w, `{"full_name":"`+strings.TrimPrefix(r.URL.Path, "/repos/")+`","default_branch":"trunk"}`)
		default:
			io.WriteString(w, `{"merged":true}`)
		}
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv),
		RepoToken: func(_ context.Context, owner, name string) (string, error) {
			if name == "elsewhere" {
				return "", errors.New("not installed")
			}
			return "ghs_t", nil
		}}
	took := func() []string {
		mu.Lock()
		defer mu.Unlock()
		out := seen
		seen = nil
		return out
	}
	bg := context.Background()
	as := c.AsPerson(bg, "octo", "ghu_p")

	// The installation's limit is used up.
	limited.Store(true)
	if _, err := c.GetRepo(bg, "acme", "app"); !errors.As(err, new(*RateLimitError)) {
		t.Fatalf("installation read: %v, want its limit", err)
	}
	took()
	for i := 0; i < 2; i++ { // the second asks with the ETag: a 304
		r, err := c.GetRepo(as, "acme", "app")
		if err != nil || r.DefaultBranch != "main" {
			t.Fatalf("person read %d: %+v %v, want their own answer", i, r, err)
		}
	}
	if got := took(); !slices.Equal(got, []string{"GET /repos/acme/app ghu_p", "GET /repos/acme/app ghu_p"}) {
		t.Fatalf("calls: %q, want two with the person's token", got)
	}
	// Merges stay the installation's: refused by its limit, nothing sent.
	if err := c.MergePull(as, "acme", "app", 1, "abc", "merge"); !errors.As(err, new(*RateLimitError)) {
		t.Fatalf("merge as a person: %v, want the installation's limit", err)
	}
	if got := took(); len(got) != 0 {
		t.Fatalf("merge sent %q while the installation's limit is used up", got)
	}
	if err := c.Limited("acme", "app"); err == nil {
		t.Fatal("the person's reads lifted the installation's limit")
	}
	u, ok := c.HourUse(bg, "acme", "app")
	if !ok || u.People != 2 || u.PeopleFromCache != 1 || u.Calls["page"]+u.Calls[""] > 1 {
		t.Fatalf("HourUse = %+v, want 2 person calls (1 from the cache) apart from the installation's", u)
	}
	if u, _ := c.HourUse(bg, "other", "app"); u.People != 0 {
		t.Fatalf("another owner's use counts the person's calls: %+v", u)
	}

	// With the limit back: writes and access reads use the installation's
	// token even for a person; a repository they can't read, and one the
	// installation doesn't reach, get the installation's answer.
	limited.Store(false)
	c.st.mu.Lock()
	for _, e := range c.st.keys {
		e.until, e.remaining, e.reset = time.Time{}, -1, time.Time{}
	}
	c.st.clients = nil // the shared clients' memory of the limit too
	c.st.mu.Unlock()
	if err := c.MergePull(as, "acme", "app", 1, "abc", "merge"); err != nil {
		t.Fatal(err)
	}
	if perm, _, err := c.Permission(as, "acme", "app", "octo"); err != nil || perm != "read" {
		t.Fatalf("Permission = %q %v", perm, err)
	}
	if got := took(); !slices.Equal(got, []string{"PUT /repos/acme/app/pulls/1/merge ghs_t", "GET /repos/acme/app/collaborators/octo/permission ghs_t"}) {
		t.Fatalf("calls: %q, want the merge and the access read with the installation's token", got)
	}
	r, err := c.GetRepo(as, "acme", "hidden")
	if err != nil || r.DefaultBranch != "trunk" {
		t.Fatalf("hidden: %+v %v, want the installation's answer", r, err)
	}
	if got := took(); !slices.Equal(got, []string{"GET /repos/acme/hidden ghu_p", "GET /repos/acme/hidden ghs_t"}) {
		t.Fatalf("calls: %q, want the person's refused read, then the installation's", got)
	}
	if _, err := c.GetRepo(as, "acme", "elsewhere"); err == nil || !strings.Contains(err.Error(), "not installed") {
		t.Fatalf("not installed: %v, want the installation's refusal", err)
	}
	if got := took(); len(got) != 0 {
		t.Fatalf("calls for a repository the installation doesn't reach: %q", got)
	}
	// No token, or a login GitHub can't have: no person.
	if c.AsPerson(bg, "octo", "") != bg || c.AsPerson(bg, "../x", "t") != bg {
		t.Fatal("AsPerson kept a person without a token or with a bad login")
	}
	if strings.Contains(fmt.Sprint(as), "ghu_p") {
		t.Fatal("the token shows when the context is printed")
	}
}

// #4244: GitHub's limit for a person's token is theirs for every owner:
// once it is used up on one owner's repository, no read for another
// owner's is tried with it until the reset.
func TestPersonLimitIsPerPersonNotPerOwner(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	var personCalls []string
	reset := time.Now().Add(time.Hour).Unix()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-RateLimit-Limit", "5000")
		w.Header().Set("X-RateLimit-Reset", fmt.Sprint(reset))
		if r.Header.Get("Authorization") == "Bearer ghu_p" {
			mu.Lock()
			personCalls = append(personCalls, r.URL.Path)
			mu.Unlock()
			w.Header().Set("X-RateLimit-Remaining", "0")
			http.Error(w, `{"message":"API rate limit exceeded"}`, http.StatusForbidden)
			return
		}
		w.Header().Set("X-RateLimit-Remaining", "4000")
		io.WriteString(w, `{"full_name":"x","default_branch":"trunk"}`)
	}))
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv),
		RepoToken: func(context.Context, string, string) (string, error) { return "ghs_t", nil }}
	as := c.AsPerson(context.Background(), "Octo", "ghu_p")
	for _, repo := range [][2]string{{"acme", "app"}, {"beta", "app"}, {"gamma", "app"}, {"acme", "other"}} {
		r, err := c.GetRepo(as, repo[0], repo[1])
		if err != nil || r.DefaultBranch != "trunk" {
			t.Fatalf("%v: %+v %v, want the installation's answer", repo, r, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(personCalls, []string{"/repos/acme/app"}) {
		t.Fatalf("person token tried for %q, want the first read only", personCalls)
	}
}

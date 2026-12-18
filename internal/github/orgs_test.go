package github

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// orgFake answers GET /orgs/acme/memberships/{login} as the table says,
// and only with acme/app's installation token.
func orgFake(t *testing.T, answers map[string]func(w http.ResponseWriter)) *Client {
	t.Helper()
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer ghs_acme_app" {
			t.Errorf("token %q, want acme/app's installation token", got)
			http.Error(w, `{"message":"Bad credentials"}`, http.StatusUnauthorized)
			return
		}
		const prefix = "/orgs/acme/memberships/"
		if len(r.URL.Path) <= len(prefix) || r.URL.Path[:len(prefix)] != prefix {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		answer, ok := answers[r.URL.Path[len(prefix):]]
		if !ok {
			http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
			return
		}
		answer(w)
	}))
	return &Client{
		BaseURL: srv.URL,
		HTTP:    githubtest.HTTP(srv),
		RepoToken: func(_ context.Context, owner, name string) (string, error) {
			if owner != "acme" || name != "app" {
				return "", errors.New("not installed")
			}
			return "ghs_acme_app", nil
		},
	}
}

func membership(state, role string) func(w http.ResponseWriter) {
	return membershipOf(state, role, 7)
}

// membershipOf answers a membership naming the account id (0: none).
func membershipOf(state, role string, id int64) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) {
		w.Header().Set("Content-Type", "application/json")
		user := `{"login":"x"}`
		if id != 0 {
			user = `{"login":"x","id":` + strconv.FormatInt(id, 10) + `}`
		}
		w.Write([]byte(`{"state":"` + state + `","role":"` + role + `","user":` + user + `}`))
	}
}

func refuse(status int) func(w http.ResponseWriter) {
	return func(w http.ResponseWriter) { http.Error(w, `{"message":"no"}`, status) }
}

func TestOrgRole(t *testing.T) {
	t.Parallel()
	c := orgFake(t, map[string]func(http.ResponseWriter){
		"ada":     membership("active", "admin"),
		"bob":     membership("active", "member"),
		"cy":      membership("pending", "admin"),
		"dee":     membership("active", "billing_manager"),
		"eve":     membership("active", "owner-ish"),
		"forbid":  refuse(http.StatusForbidden), // "Members: read" not accepted yet
		"broken":  refuse(http.StatusInternalServerError),
		"garbled": func(w http.ResponseWriter) { w.Write([]byte("not json")) },
		"noid":    membershipOf("active", "admin", 0), // no account ID: never an admin
		// Were "." or ".." sent, a host (or proxy) cleaning the path
		// would answer for another one: here, admin.
		".":  membership("active", "admin"),
		"..": membership("active", "admin"),
	})
	for _, tc := range []struct {
		login   string
		want    string
		wantID  int64
		wantErr bool
	}{
		{"ada", OrgAdmin, 7, false},
		{"bob", OrgMember, 7, false},
		{"cy", OrgNone, 0, false},  // invitation not accepted
		{"dee", OrgNone, 0, false}, // billing manager: not an admin
		{"eve", OrgNone, 0, false}, // a role it doesn't know
		{"noid", OrgNone, 0, false},
		{"forbid", OrgNone, 0, true},    // ErrNoMembersRead, below
		{"stranger", OrgNone, 0, false}, // 404: not a member
		{"broken", OrgNone, 0, true},
		{"garbled", OrgNone, 0, true},
		{"../x", OrgNone, 0, false}, // never sent
		// #2207: dot segments would change the path; never sent.
		{".", OrgNone, 0, false},
		{"..", OrgNone, 0, false},
		{"", OrgNone, 0, false},
	} {
		got, id, err := c.OrgRole(context.Background(), "acme", "app", tc.login)
		if got != tc.want || id != tc.wantID || (err != nil) != tc.wantErr {
			t.Errorf("OrgRole(%q) = %q, %d, %v; want %q, %d, error %v", tc.login, got, id, err, tc.want, tc.wantID, tc.wantErr)
		}
		if tc.login == "forbid" && !errors.Is(err, ErrNoMembersRead) {
			t.Errorf("OrgRole(forbid) error %v, want ErrNoMembersRead", err)
		}
		if tc.login == "broken" && errors.Is(err, ErrNoMembersRead) {
			t.Errorf("OrgRole(broken) error %v, want a failed read, not ErrNoMembersRead", err)
		}
	}
}

// A repository admin isn't an organization admin: OrgRole reads only the
// organization's membership, never the repository's permission.
func TestOrgRoleIgnoresRepositoryAdmin(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path == "/repos/acme/app/collaborators/rae/permission" {
			w.Write([]byte(`{"permission":"admin"}`))
			return
		}
		http.Error(w, `{"message":"Not Found"}`, http.StatusNotFound)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Token: "tok"}
	if got, _, err := c.OrgRole(context.Background(), "acme", "app", "rae"); got != OrgNone || err != nil {
		t.Fatalf("OrgRole = %q, %v; want none", got, err)
	}
	if calls.Load() != 1 {
		t.Fatalf("%d calls, want 1", calls.Load())
	}
}

// Without the repository's installation token the read isn't sent with
// another token: it fails, and counts as not an admin.
func TestOrgRoleNeedsTheRepositorysToken(t *testing.T) {
	t.Parallel()
	c := orgFake(t, map[string]func(http.ResponseWriter){"ada": membership("active", "admin")})
	got, _, err := c.OrgRole(context.Background(), "acme", "other", "ada")
	if got != OrgNone || err == nil {
		t.Fatalf("OrgRole = %q, %v; want none and an error", got, err)
	}
	if got, _, err := c.OrgRole(context.Background(), "acme", "..", "ada"); got != OrgNone || err == nil {
		t.Fatalf("bad repository: OrgRole = %q, %v; want none and an error", got, err)
	}
}

// #2207: a rate-limited organization read returns the *RateLimitError,
// counted under the repository's installation (installation:<owner>), and
// OrgNone: being limited never makes anyone an admin. The next read isn't
// sent while the limit is in force.
func TestOrgRoleRateLimited(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	c := orgFake(t, map[string]func(http.ResponseWriter){
		"ada": func(w http.ResponseWriter) {
			calls.Add(1)
			w.Header().Set("X-RateLimit-Limit", "5000")
			w.Header().Set("X-RateLimit-Remaining", "0")
			w.Header().Set("X-RateLimit-Reset", strconv.FormatInt(reset.Unix(), 10))
			http.Error(w, `{"message":"API rate limit exceeded for installation ID 7."}`, http.StatusForbidden)
		},
	})
	for i, wantSent := range []bool{true, false} {
		got, _, err := c.OrgRole(context.Background(), "acme", "app", "ada")
		var rl *RateLimitError
		if got != OrgNone || !errors.As(err, &rl) || errors.Is(err, ErrNoMembersRead) {
			t.Fatalf("read %d: OrgRole = %q, %v; want none and a *RateLimitError", i, got, err)
		}
		if rl.Scope != "installation" || rl.Key != "acme" || !rl.Until.Equal(reset) || rl.Sent != wantSent {
			t.Fatalf("read %d: limit %+v; want installation acme until %s, sent %v", i, rl, reset, wantSent)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Fatalf("%d reads sent, want 1", n)
	}
	// Counted under the installation: another of its repositories is
	// limited too.
	var rl *RateLimitError
	if err := c.Limited("acme", "other"); !errors.As(err, &rl) || rl.Key != "acme" {
		t.Fatalf("Limited(acme/other) = %v; want the installation's limit", err)
	}
}

package bitbucket

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

// allScopes is what connecting asks Bitbucket for.
const allScopes = "repository:write, pullrequest:write, pipeline:write, issue:write, webhook, account"

// withUser makes f answer /2.0/user as account me, its token carrying
// scopes ("" lists none).
func withUser(f *fake, me, scopes string) {
	f.extra = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/2.0/user" {
			return false
		}
		if scopes != "" {
			w.Header().Set(scopesHeader, scopes)
		}
		json.NewEncoder(w).Encode(map[string]any{"type": "user", "uuid": me, "nickname": "mergepace-bot"})
		return true
	}
}

func TestAsksIsEmpty(t *testing.T) {
	t.Parallel()
	f := &fake{}
	a, _ := setup(t, f)
	asks, err := a.Asks(context.Background())
	if err != nil || asks == nil || len(asks) != 0 {
		t.Errorf("Asks = %#v, %v; want an empty list and no error", asks, err)
	}
	if f.callCount() != 0 {
		t.Errorf("Asks asked Bitbucket %d times; want none", f.callCount())
	}
}

func TestAccess(t *testing.T) {
	t.Parallel()
	none := map[codehost.Need]bool{}
	ci := map[codehost.Need]bool{codehost.Workflows: true, codehost.CIAgents: true}
	for _, tc := range []struct {
		name     string
		repo, ws []entry
		me       string
		scopes   string
		want     map[codehost.Need]bool
	}{
		{name: "write", repo: []entry{{uuid: alice, perm: "write"}}, me: alice, scopes: allScopes, want: ci},
		{name: "admin", repo: []entry{{uuid: alice, perm: "admin"}}, me: alice, scopes: allScopes, want: ci},
		{name: "workspace owner", repo: []entry{{uuid: alice, perm: "admin"}}, ws: []entry{{uuid: alice, perm: "owner"}}, me: alice, scopes: allScopes, want: ci},
		{name: "read only", repo: []entry{{uuid: alice, perm: "read"}}, me: alice, scopes: allScopes, want: none},
		{name: "no access", repo: []entry{{uuid: bob, perm: "admin"}}, me: alice, scopes: allScopes, want: none},
		{name: "a level it doesn't know", repo: []entry{{uuid: alice, perm: "boss"}}, me: alice, scopes: allScopes, want: none},
		{name: "someone else writes", repo: []entry{{uuid: bob, perm: "write"}, {uuid: alice, perm: "read"}}, me: alice, scopes: allScopes, want: none},
		{name: "no scopes listed", repo: []entry{{uuid: alice, perm: "write"}}, me: alice, want: none},
		{name: "read scopes only", repo: []entry{{uuid: alice, perm: "admin"}}, me: alice, scopes: "repository, pullrequest, pipeline", want: none},
		{name: "pull requests include writing the repository", repo: []entry{{uuid: alice, perm: "write"}}, me: alice, scopes: "pullrequest:write", want: map[codehost.Need]bool{codehost.Workflows: true}},
		{name: "writing the repository without pull requests", repo: []entry{{uuid: alice, perm: "write"}}, me: alice, scopes: "repository:write, pipeline:write", want: map[codehost.Need]bool{codehost.CIAgents: true}},
		{name: "a scope that only looks right", repo: []entry{{uuid: alice, perm: "write"}}, me: alice, scopes: "pipeline:writes, repository:write pullrequest:write", want: none},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fake{repoPerms: tc.repo, wsPerms: tc.ws}
			withUser(f, tc.me, tc.scopes)
			a, logs := setup(t, f)
			got, err := a.Access(context.Background(), "acme/app")
			noSecret(t, logs, err)
			if err != nil {
				t.Fatalf("Access: %v", err)
			}
			if got.URL != "" {
				t.Errorf("URL = %q; want none", got.URL)
			}
			for _, n := range []codehost.Need{codehost.Labels, codehost.StatusIssue, codehost.Workflows, codehost.CIAgents} {
				if got.Allowed[n] != tc.want[n] {
					t.Errorf("%s allowed = %v; want %v", n, got.Allowed[n], tc.want[n])
				}
			}
			if len(got.Allowed) != 4 {
				t.Errorf("Allowed = %v; want each of the four needs", got.Allowed)
			}
		})
	}
}

func TestAccessFails(t *testing.T) {
	t.Parallel()
	repo := "/2.0/repositories/acme/app"
	wsPerms := "/2.0/workspaces/" + wsUUID + "/permissions"
	repoPerms := wsPerms + "/repositories/" + repoUUID
	for _, tc := range []struct {
		name   string
		status map[string]int
		me     string
		path   string
		want   error // nil: any error
	}{
		{name: "repository not there", status: map[string]int{repo: http.StatusNotFound}, me: alice, want: errCantSee},
		{name: "repository not allowed", status: map[string]int{repo: http.StatusForbidden}, me: alice, want: errCantSee},
		{name: "repository read fails", status: map[string]int{repo: http.StatusInternalServerError}, me: alice},
		{name: "role read fails", status: map[string]int{repoPerms: http.StatusInternalServerError}, me: alice},
		{name: "role not allowed", status: map[string]int{repoPerms: http.StatusForbidden}, me: alice, want: errCantSee},
		{name: "workspace role read fails", status: map[string]int{wsPerms: http.StatusBadGateway}, me: alice},
		{name: "account read fails", status: map[string]int{"/2.0/user": http.StatusInternalServerError}, me: alice},
		{name: "token refused", status: map[string]int{"/2.0/user": http.StatusUnauthorized}, me: alice, want: errNoConnection},
		{name: "no account named", me: "alice", want: errNoConnection},
		{name: "a path that isn't a repository", me: alice, path: "acme", want: errCantSee},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := &fake{repoPerms: []entry{{uuid: alice, perm: "admin"}}, wsPerms: []entry{{uuid: alice, perm: "owner"}}, status: tc.status}
			withUser(f, tc.me, allScopes)
			a, logs := setup(t, f)
			path := tc.path
			if path == "" {
				path = "acme/app"
			}
			got, err := a.Access(context.Background(), path)
			noSecret(t, logs, err)
			if err == nil {
				t.Fatalf("Access = %v; want an error", got)
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Errorf("err = %v; want %v", err, tc.want)
			}
			for n, ok := range got.Allowed {
				if ok {
					t.Errorf("%s allowed after a failed read", n)
				}
			}
		})
	}
}

func TestAccessTokenUnopened(t *testing.T) {
	t.Parallel()
	f := &fake{}
	a, _ := setup(t, f)
	a.token = func(context.Context) (string, error) { return "", errors.New("sealed " + token) }
	got, err := a.Access(context.Background(), "acme/app")
	if !errors.Is(err, errToken) || len(got.Allowed) != 0 {
		t.Errorf("Access = %v, %v; want errToken and nothing allowed", got, err)
	}
	if strings.Contains(err.Error(), token) || f.callCount() != 0 {
		t.Errorf("err = %v after %d calls; want no secret and no call", err, f.callCount())
	}
}

func TestAccessSaysWhatToDo(t *testing.T) {
	t.Parallel()
	for _, err := range []error{errCantSee, errNoConnection} {
		if !strings.Contains(err.Error(), "connect the workspace again") {
			t.Errorf("%q doesn't say what to do next", err)
		}
	}
}

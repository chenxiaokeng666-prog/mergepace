package gitlab

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost"
)

var allNeeds = []codehost.Need{codehost.Labels, codehost.StatusIssue, codehost.CIAgents, codehost.Workflows}

// permsFake answers the reads Access makes: projects by escaped path,
// the token's scopes as a personal access token (pat) and as an OAuth
// token (oauth). A nil answer is 404; a number is that status.
type permsFake struct {
	mu       sync.Mutex
	projects map[string]any
	pat      any
	oauth    any
	paths    []string
}

func (f *permsFake) handle(w http.ResponseWriter, r *http.Request, p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	var v any
	switch {
	case strings.HasPrefix(p, "/projects/perm%2F"):
		v = f.projects[strings.TrimPrefix(p, "/projects/")]
	case p == "/personal_access_tokens/self":
		v = f.pat
	case p == "/oauth/token/info":
		v = f.oauth
	default:
		return false
	}
	f.paths = append(f.paths, p)
	switch v := v.(type) {
	case nil:
		w.WriteHeader(http.StatusNotFound)
	case int:
		w.WriteHeader(v)
		_, _ = w.Write([]byte(`{"message":"boom ` + token + `"}`))
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	return true
}

func (f *permsFake) reads() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.paths)
}

// project is a project answer: the connection's level on the project and
// on its group (-1: not said), and extra fields on top.
func permProject(projectLevel, groupLevel int, extra map[string]any) map[string]any {
	perms := map[string]any{"project_access": nil, "group_access": nil}
	if projectLevel >= 0 {
		perms["project_access"] = map[string]any{"access_level": projectLevel}
	}
	if groupLevel >= 0 {
		perms["group_access"] = map[string]any{"access_level": groupLevel}
	}
	p := map[string]any{"id": 301, "archived": false, "permissions": perms,
		"issues_access_level": "enabled", "builds_access_level": "enabled"}
	for k, v := range extra {
		p[k] = v
	}
	return p
}

var apiPAT = map[string]any{"scopes": []string{"api"}, "active": true, "revoked": false}

func permsAdapter(t *testing.T, f *permsFake) *Adapter {
	t.Helper()
	srv, _ := fakeGitLabWith(t, f.handle)
	return newAdapter(t, srv)
}

func wantAllowed(t *testing.T, name string, acc codehost.Access, want map[codehost.Need]bool) {
	t.Helper()
	for _, n := range allNeeds {
		if acc.Allowed[n] != want[n] {
			t.Errorf("%s: %s allowed = %v, want %v", name, n, acc.Allowed[n], want[n])
		}
	}
	if acc.URL != "" {
		t.Errorf("%s: URL = %q, want none", name, acc.URL)
	}
}

func all(v bool) map[codehost.Need]bool {
	m := map[codehost.Need]bool{}
	for _, n := range allNeeds {
		m[n] = v
	}
	return m
}

func TestAsksIsEmpty(t *testing.T) {
	t.Parallel()
	a := permsAdapter(t, &permsFake{})
	asks, err := a.Asks(context.Background())
	if err != nil || asks == nil || len(asks) != 0 {
		t.Fatalf("Asks = %v, %v; want an empty list and no error", asks, err)
	}
}

func TestAccessByLevelAndParts(t *testing.T) {
	t.Parallel()
	noIssues := all(true)
	noIssues[codehost.Labels], noIssues[codehost.StatusIssue] = false, false
	noCI := all(true)
	noCI[codehost.CIAgents] = false
	for _, tc := range []struct {
		name    string
		project map[string]any
		want    map[codehost.Need]bool
	}{
		{"developer", permProject(levelDeveloper, -1, nil), all(true)},
		{"maintainer through the group", permProject(-1, levelMaintainer, nil), all(true)},
		{"owner", permProject(levelOwner, -1, nil), all(true)},
		{"the higher of the two", permProject(levelReporter, levelDeveloper, nil), all(true)},
		{"reporter", permProject(levelReporter, levelReporter, nil), all(false)},
		{"guest", permProject(levelGuest, -1, nil), all(false)},
		{"planner", permProject(levelPlanner, -1, nil), all(false)},
		{"a level it doesn't know", permProject(35, 45, nil), all(false)},
		{"no level said", permProject(-1, -1, nil), all(false)},
		{"no permissions said", permProject(levelOwner, -1, map[string]any{"permissions": nil}), all(false)},
		{"archived", permProject(levelOwner, -1, map[string]any{"archived": true}), all(false)},
		{"private issues and CI", permProject(levelDeveloper, -1, map[string]any{"issues_access_level": "private", "builds_access_level": "private"}), all(true)},
		{"issues off", permProject(levelDeveloper, -1, map[string]any{"issues_access_level": "disabled"}), noIssues},
		{"issues level it doesn't know", permProject(levelDeveloper, -1, map[string]any{"issues_access_level": "sometimes"}), noIssues},
		{"CI off", permProject(levelDeveloper, -1, map[string]any{"builds_access_level": "disabled"}), noCI},
		{"older server, flags on", permProject(levelDeveloper, -1, map[string]any{"issues_access_level": nil, "builds_access_level": nil, "issues_enabled": true, "jobs_enabled": true}), all(true)},
		{"older server, flags off", permProject(levelDeveloper, -1, map[string]any{"issues_access_level": nil, "builds_access_level": nil, "issues_enabled": false, "jobs_enabled": false}), noIssuesNoCI()},
		{"no part said", permProject(levelDeveloper, -1, map[string]any{"issues_access_level": nil, "builds_access_level": nil}), noIssuesNoCI()},
	} {
		f := &permsFake{projects: map[string]any{"perm%2Fapp": tc.project}, pat: apiPAT}
		a := permsAdapter(t, f)
		acc, err := a.Access(context.Background(), "perm/app")
		if err != nil {
			t.Fatalf("%s: Access = %v", tc.name, err)
		}
		wantAllowed(t, tc.name, acc, tc.want)
	}
}

func noIssuesNoCI() map[codehost.Need]bool {
	m := all(false)
	m[codehost.Workflows] = true
	return m
}

func TestAccessNeedsTheAPIScope(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		pat, oauth any
		want       bool
	}{
		{"access token with api", apiPAT, nil, true},
		{"access token with read_api only", map[string]any{"scopes": []string{"read_api", "read_repository"}, "active": true}, nil, false},
		{"access token no longer active", map[string]any{"scopes": []string{"api"}, "active": false}, nil, false},
		{"access token revoked", map[string]any{"scopes": []string{"api"}, "active": true, "revoked": true}, nil, false},
		{"access token that doesn't say it's active", map[string]any{"scopes": []string{"api"}}, nil, false},
		{"OAuth token with api", http.StatusUnauthorized, map[string]any{"scope": []string{"api"}}, true},
		{"OAuth token with api in scopes", nil, map[string]any{"scopes": []string{"read_user", "api"}}, true},
		{"OAuth token with its scope as words", http.StatusForbidden, map[string]any{"scope": "read_user api"}, true},
		{"OAuth token with read_api only", nil, map[string]any{"scope": []string{"read_api"}}, false},
		{"OAuth token with odd scopes", nil, map[string]any{"scope": map[string]any{"api": true}}, false},
		{"a token neither says anything for", nil, http.StatusUnauthorized, false},
	} {
		f := &permsFake{projects: map[string]any{"perm%2Fapp": permProject(levelMaintainer, -1, nil)}, pat: tc.pat, oauth: tc.oauth}
		a := permsAdapter(t, f)
		acc, err := a.Access(context.Background(), "perm/app")
		if err != nil {
			t.Fatalf("%s: Access = %v", tc.name, err)
		}
		wantAllowed(t, tc.name, acc, all(tc.want))
	}
}

func TestAccessARepositoryItCantSeeSaysWhatToDo(t *testing.T) {
	t.Parallel()
	f := &permsFake{projects: map[string]any{"perm%2Fhidden": http.StatusForbidden, "perm%2Fodd": map[string]any{"id": 0}}, pat: apiPAT}
	a := permsAdapter(t, f)
	for _, repo := range []string{"perm/gone", "perm/hidden", "perm/odd", "", "perm", "perm//app", "perm/../app"} {
		acc, err := a.Access(context.Background(), repo)
		if !errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("Access(%q) = %v; want not found", repo, err)
		}
		if err != nil && !strings.Contains(err.Error(), "connect the group again") {
			t.Errorf("Access(%q) error %q doesn't say what to do next", repo, err)
		}
		if len(acc.Allowed) != 0 {
			t.Errorf("Access(%q) allowed %v", repo, acc.Allowed)
		}
	}
	if a.perms.len() != 0 {
		t.Errorf("a refusal was kept: %d entries", a.perms.len())
	}
}

func TestAccessAFailedReadIsAnErrorWithNothingAllowed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		f    *permsFake
	}{
		{"project read fails", &permsFake{projects: map[string]any{"perm%2Fapp": http.StatusInternalServerError}, pat: apiPAT}},
		{"scope read fails", &permsFake{projects: map[string]any{"perm%2Fapp": permProject(levelOwner, -1, nil)}, pat: http.StatusInternalServerError}},
		{"OAuth scope read fails", &permsFake{projects: map[string]any{"perm%2Fapp": permProject(levelOwner, -1, nil)}, oauth: http.StatusBadGateway}},
	} {
		a := permsAdapter(t, tc.f)
		acc, err := a.Access(context.Background(), "perm/app")
		if err == nil {
			t.Fatalf("%s: Access = %v, nil; want an error", tc.name, acc)
		}
		if errors.Is(err, codehost.ErrNotFound) {
			t.Errorf("%s: a failed read reads as not found: %v", tc.name, err)
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("%s: error holds the token: %v", tc.name, err)
		}
		if len(acc.Allowed) != 0 {
			t.Errorf("%s: allowed %v", tc.name, acc.Allowed)
		}
		// Not kept: the next try reads again.
		if a.perms.len() != 0 {
			t.Errorf("%s: a failure was kept", tc.name)
		}
		// Through Plan, a failure decides nothing.
		if tr := codehost.Plan(context.Background(), a, "perm/app", codehost.Labels); !tr.Unread {
			t.Errorf("%s: Plan = %+v; want unread", tc.name, tr)
		}
	}
}

func TestAccessWithoutAWorkingTokenAllowsNothing(t *testing.T) {
	t.Parallel()
	f := &permsFake{projects: map[string]any{"perm%2Fapp": permProject(levelOwner, -1, nil)}, pat: apiPAT}
	srv, _ := fakeGitLabWith(t, f.handle)
	a := newAdapter(t, srv)
	a.token = func(context.Context) (string, error) { return "", errors.New("sealed " + token) }
	acc, err := a.Access(context.Background(), "perm/app")
	if err == nil || len(acc.Allowed) != 0 {
		t.Fatalf("Access = %v, %v; want an error and nothing allowed", acc, err)
	}
	if strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "connect the group again") {
		t.Errorf("error = %q", err)
	}
}

func TestPlanOnGitLabSaysWhatToDoByHand(t *testing.T) {
	t.Parallel()
	f := &permsFake{projects: map[string]any{
		"perm%2Fwrite": permProject(levelDeveloper, -1, nil),
		"perm%2Fread":  permProject(levelReporter, -1, nil),
	}, pat: apiPAT}
	a := permsAdapter(t, f)
	if tr := codehost.Plan(context.Background(), a, "perm/write", allNeeds...); !tr.Ready() {
		t.Errorf("Plan(write) = %+v; want ready", tr)
	}
	tr := codehost.Plan(context.Background(), a, "perm/read", allNeeds...)
	if tr.Unread || len(tr.Ask) != 0 || len(tr.Cannot) != len(allNeeds) {
		t.Errorf("Plan(read) = %+v; want every need done by hand, nothing asked", tr)
	}
}

func TestAccessIsKeptUntilRecheckOrItsTime(t *testing.T) {
	t.Parallel()
	f := &permsFake{projects: map[string]any{"perm%2Fapp": permProject(levelDeveloper, -1, nil)}, pat: apiPAT}
	a := permsAdapter(t, f)
	now := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	a.http.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	ctx := context.Background()
	acc, err := a.Access(ctx, "perm/app")
	if err != nil {
		t.Fatal(err)
	}
	first := f.reads()
	acc.Allowed[codehost.Labels] = false // a caller's change stays its own
	acc, _ = a.Access(ctx, "perm/app")
	if f.reads() != first {
		t.Errorf("a second Access read GitLab again: %d reads, want %d", f.reads(), first)
	}
	if !acc.Allowed[codehost.Labels] {
		t.Error("a caller's change reached what is kept")
	}

	// A change on GitLab shows after Recheck.
	f.mu.Lock()
	f.projects["perm%2Fapp"] = permProject(levelReporter, -1, nil)
	f.mu.Unlock()
	a.Recheck("perm/app")
	acc, _ = a.Access(ctx, "perm/app")
	wantAllowed(t, "after Recheck", acc, all(false))

	// And after its time.
	f.mu.Lock()
	f.projects["perm%2Fapp"] = permProject(levelOwner, -1, nil)
	f.mu.Unlock()
	before := f.reads()
	mu.Lock()
	now = now.Add(accessTTL)
	mu.Unlock()
	acc, _ = a.Access(ctx, "perm/app")
	if f.reads() == before {
		t.Error("an old answer was used past its time")
	}
	wantAllowed(t, "after its time", acc, all(true))
}

func TestAccessCacheIsBounded(t *testing.T) {
	t.Parallel()
	var c accessCache
	start := time.Date(2026, 11, 29, 9, 0, 0, 0, time.UTC)
	acc := codehost.Access{Allowed: map[codehost.Need]bool{codehost.Labels: true}}
	for i := 0; i <= accessMax; i++ {
		c.put("perm/r"+itoa(i), acc, start.Add(time.Duration(i)*time.Millisecond))
	}
	if c.len() != accessMax {
		t.Errorf("kept %d, want at most %d", c.len(), accessMax)
	}
	now := start.Add(time.Second)
	if _, ok := c.get("perm/r0", now); ok {
		t.Error("the oldest wasn't the one dropped")
	}
	if _, ok := c.get("perm/r"+itoa(accessMax), now); !ok {
		t.Error("the newest was dropped")
	}
}

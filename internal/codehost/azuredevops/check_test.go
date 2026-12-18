package azuredevops

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/codehost"
)

var _ codehost.CheckReporter = (*Adapter)(nil)

// statusFake answers the commit status create as Azure DevOps does. The
// commit's first character picks a refusal: "1" 403, "2" 404, "3" 401. Its
// answers quote the token, so a test sees it never reaches an error.
type statusFake struct {
	mu     sync.Mutex
	bodies []map[string]any
	paths  []string
}

func (f *statusFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	b, _ := io.ReadAll(r.Body)
	var in map[string]any
	_ = json.Unmarshal(b, &in)
	f.mu.Lock()
	f.bodies = append(f.bodies, in)
	f.paths = append(f.paths, r.URL.Path)
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	parts := strings.Split(r.URL.Path, "/")
	sha := parts[len(parts)-2]
	status := http.StatusCreated
	switch sha[0] {
	case '1':
		status = http.StatusForbidden
	case '2':
		status = http.StatusNotFound
	case '3':
		status = http.StatusUnauthorized
	case '4':
		status = http.StatusInternalServerError
	}
	w.WriteHeader(status)
	_, _ = w.Write([]byte(`{"message":"refused for ` + token + `"}`))
}

func TestReportCheckSendsTheMappedState(t *testing.T) {
	t.Parallel()
	f := &statusFake{}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	a := newAdapter(t, srv)
	head := strings.Repeat("a", 40)
	long := strings.Repeat("word ", 100)
	for _, c := range []struct {
		name  string
		check codehost.Check
		state string
	}{
		{"pending", codehost.Check{State: codehost.CheckPending, Title: "Waiting for CI"}, "pending"},
		{"pass", codehost.Check{State: codehost.CheckPass, Title: "Allowed to merge", URL: "https://mp.example/pr/1"}, "succeeded"},
		{"fail", codehost.Check{State: codehost.CheckFail, Title: "Not yet", Summary: "Needs a review"}, "failed"},
		{"unknown fails closed", codehost.Check{State: "maybe", Title: "?"}, "failed"},
		{"empty fails closed", codehost.Check{Title: "?"}, "failed"},
		{"long summary", codehost.Check{State: codehost.CheckPass, Title: "T", Summary: long}, "succeeded"},
		{"not a web link", codehost.Check{State: codehost.CheckPass, Title: "T", URL: "javascript:alert(1)"}, "succeeded"},
	} {
		before := len(f.bodies)
		if err := a.ReportCheck(context.Background(), strings.ToUpper(repoID), strings.ToUpper(head), c.check); err != nil {
			t.Fatalf("%s: ReportCheck = %v", c.name, err)
		}
		if len(f.bodies) != before+1 {
			t.Fatalf("%s: %d calls; want 1", c.name, len(f.bodies)-before)
		}
		got := f.bodies[before]
		if got["state"] != c.state {
			t.Errorf("%s: state = %v; want %s", c.name, got["state"], c.state)
		}
		if ctx, _ := got["context"].(map[string]any); ctx["name"] != "merge-rules" || ctx["genre"] != "mergepace" {
			t.Errorf("%s: context = %v; want mergepace/merge-rules", c.name, got["context"])
		}
		if want := "/acme/_apis/git/repositories/" + repoID + "/commits/" + head + "/statuses"; f.paths[before] != want {
			t.Errorf("%s: path %q; want %q", c.name, f.paths[before], want)
		}
		if d, _ := got["description"].(string); len([]rune(d)) > maxDescription {
			t.Errorf("%s: description has %d characters", c.name, len([]rune(d)))
		}
		if u, has := got["targetUrl"]; has != (c.check.URL == "https://mp.example/pr/1") || (has && u != c.check.URL) {
			t.Errorf("%s: targetUrl = %v", c.name, u)
		}
	}
	if d := f.bodies[2]["description"]; d != "Not yet Needs a review" {
		t.Errorf("description = %q; want title and summary", d)
	}
}

func TestReportCheckRefusals(t *testing.T) {
	t.Parallel()
	f := &statusFake{}
	srv := httptest.NewTLSServer(f)
	t.Cleanup(srv.Close)
	a := newAdapter(t, srv)
	ck := codehost.Check{State: codehost.CheckPass, Title: "ok"}
	for _, c := range []struct {
		name, sha, repo string
		want            error
		sends           int
	}{
		{"no status access", "1" + strings.Repeat("a", 39), repoID, errCheckRefused, 1},
		{"not signed in", "3" + strings.Repeat("a", 39), repoID, errCheckRefused, 1},
		{"no such commit", "2" + strings.Repeat("a", 39), repoID, errCheckMissing, 1},
		{"not a commit", "abc", repoID, codehost.ErrNotFound, 0},
		{"not a repository ID", strings.Repeat("a", 40), "../" + repoID, codehost.ErrNotFound, 0},
	} {
		before := len(f.bodies)
		err := a.ReportCheck(context.Background(), c.repo, c.sha, ck)
		if !errors.Is(err, c.want) {
			t.Errorf("%s: ReportCheck = %v; want %v", c.name, err, c.want)
		}
		if got := len(f.bodies) - before; got != c.sends {
			t.Errorf("%s: %d calls; want %d", c.name, got, c.sends)
		}
	}
	err := a.ReportCheck(context.Background(), repoID, "4"+strings.Repeat("a", 39), ck)
	if err == nil || strings.Contains(err.Error(), token) {
		t.Errorf("a failing answer gave %v; want an error without the token", err)
	}
	for _, e := range []error{errCheckRefused, errCheckMissing} {
		if !strings.Contains(e.Error(), ", then") || strings.Contains(e.Error(), token) {
			t.Errorf("%q doesn't say what to do", e)
		}
	}
	a.token = func(context.Context) (string, error) { return "", errors.New("sealed " + token) }
	if err := a.ReportCheck(context.Background(), repoID, strings.Repeat("a", 40), ck); !errors.Is(err, errToken) {
		t.Errorf("without a token = %v; want errToken", err)
	}
}

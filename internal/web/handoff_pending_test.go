package web

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/settings"
)

// memHandoffs is route.HandoffStore in memory.
type memHandoffs struct {
	mu   sync.Mutex
	rows []route.Handoff
	fail bool
}

func (m *memHandoffs) SaveHandoff(_ context.Context, _ string, h route.Handoff, _ time.Duration, _ int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail {
		return errors.New("database down")
	}
	m.rows = append(m.rows, h)
	return nil
}

func (m *memHandoffs) Handoffs(context.Context, string, int) ([]route.Handoff, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.rows), nil
}

func (m *memHandoffs) EndHandoff(context.Context, string, string, time.Time) error { return nil }

func (m *memHandoffs) saved() []route.Handoff {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.rows)
}

// release_claim with pushed_branch (#6256) saves the branch with the task
// before the claim ends, and only the branch Mergepace named for the task
// (or a numbered one after it): any other, a bad name, one sent with a
// reason, a server that keeps no hand-offs, or a save that fails is
// refused, saves nothing and keeps the claim (fail closed).
func TestAPIReleaseSavesPushedBranch(t *testing.T) {
	t.Parallel()
	srv, app, done := countingAPIServer(t, "secret", nil)
	defer done()
	code, out := post(t, srv.URL+"/api/v1/next", "secret", `{"repo":"acme/app","agent":"builder-1"}`)
	if code != 200 || out["status"] != "assigned" {
		t.Fatalf("next: %d %v", code, out)
	}
	id := out["lease"].(map[string]any)["id"].(string)
	branch, _ := out["branch"].(string)
	if branch == "" {
		t.Fatalf("next named no branch: %v", out)
	}
	release := func(body string) (int, map[string]any) {
		t.Helper()
		return post(t, srv.URL+"/api/v1/release", "secret", `{"lease_id":"`+id+`"`+body+`}`)
	}

	// No store on this server: refused, the claim kept.
	if code, out := release(`,"pushed_branch":"` + branch + `"`); code != http.StatusUnprocessableEntity ||
		!strings.Contains(out["error"].(string), "Your claim is kept") {
		t.Fatalf("release with no store: %d %v", code, out)
	}
	h := &memHandoffs{}
	app.Router.Handoffs = h
	for _, bad := range []string{
		`,"pushed_branch":"other/branch"`,
		`,"pushed_branch":"` + branch + `-x"`,
		`,"pushed_branch":"` + branch + `-1"`,
		`,"pushed_branch":"a..b"`,
		`,"pushed_branch":"` + branch + `","reason":"no_docs_needed"`,
		`,"pushed_branch":"` + branch + `","why":"two\nlines"`,
		`,"why":"two\nlines, no branch"`,
	} {
		if code, out := release(bad); code != http.StatusUnprocessableEntity {
			t.Errorf("release%s: %d %v, want 422", bad, code, out)
		}
	}
	if len(h.saved()) != 0 {
		t.Fatalf("refused releases saved %+v", h.saved())
	}
	h.fail = true
	if code, _ := release(`,"pushed_branch":"` + branch + `"`); code != http.StatusServiceUnavailable || len(h.saved()) != 0 {
		t.Fatalf("release on a failing store: %d", code)
	}
	h.fail = false
	// The claim is still there: a numbered branch after the named one is
	// saved, and the claim given back.
	code, out = release(`,"pushed_branch":"` + branch + `-2","why":"the code host refused the pull request"`)
	if code != 200 || out["status"] != "released" || out["pushed_branch"] != branch+"-2" {
		t.Fatalf("release: %d %v", code, out)
	}
	got := h.saved()
	if len(got) != 1 || got[0].Task != "#6" || got[0].Branch != branch+"-2" || got[0].Why != "the code host refused the pull request" || len(got[0].Paths) == 0 {
		t.Fatalf("saved %+v", got)
	}
	if code, _ := release(""); code != http.StatusNotFound {
		t.Fatalf("second release: %d, want 404", code)
	}
}

// A hand-out continuing a pushed branch starts with the line saying so,
// names that branch where it would name another, and answers it as its
// branch.
func TestHandoutContinuesPushedBranch(t *testing.T) {
	t.Parallel()
	s := &Server{Settings: &settings.Store{Base: config.Default()}}
	res := assignedTo("#93", nil)
	res.ContinueBranch = "feat/93-web-2"
	in := s.handoutInstructions("acme/app", res)
	if !strings.HasPrefix(in, "Finish the work on branch feat/93-web-2 and open the pull request from it; don't build it again. Work on #93 in acme/app on a branch named feat/93-web-2,") {
		t.Fatalf("instructions: %q", in)
	}
	if b := s.handoutBranch("acme/app", res); b != "feat/93-web-2" {
		t.Fatalf("branch %q", b)
	}
	// No hand-off: as before.
	res.ContinueBranch = ""
	if in := s.handoutInstructions("acme/app", res); in != s.instructions("acme/app", res) || s.handoutBranch("acme/app", res) != "feat/93" {
		t.Fatalf("without a hand-off: %q", in)
	}
}

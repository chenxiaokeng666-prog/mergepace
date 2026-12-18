package web

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeBranchPushes is a BranchPushStore in memory; fail makes every call
// fail.
type fakeBranchPushes struct {
	mu     sync.Mutex
	pushes map[string]time.Time // "repo branch"
	fail   bool
}

func (f *fakeBranchPushes) SaveBranchPush(_ context.Context, repo, branch string, at time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("down")
	}
	if f.pushes == nil {
		f.pushes = map[string]time.Time{}
	}
	f.pushes[strings.ToLower(repo)+" "+branch] = at
	return nil
}

func (f *fakeBranchPushes) DropBranchPush(_ context.Context, repo, branch string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return errors.New("down")
	}
	delete(f.pushes, strings.ToLower(repo)+" "+branch)
	return nil
}

func (f *fakeBranchPushes) BranchPushes(_ context.Context, repo, branch string) (map[string]time.Time, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail {
		return nil, errors.New("down")
	}
	out := map[string]time.Time{}
	for k, at := range f.pushes {
		r, b, _ := strings.Cut(k, " ")
		if r != strings.ToLower(repo) {
			continue
		}
		if n, ok := strings.CutPrefix(b, branch+"-"); b == branch || (ok && n != "" && strings.Trim(n, "0123456789") == "") {
			out[b] = at
		}
	}
	return out, nil
}

func (f *fakeBranchPushes) saved() map[string]time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return maps.Clone(f.pushes)
}

// A signed push to a branch other than the default one is saved with the
// push's own time, a deleted branch is forgotten, and pushes to the
// default branch, tags or unsigned ones save nothing (#4220).
func TestWebhookSavesBranchPushes(t *testing.T) {
	t.Parallel()
	app, url, done := issuesApp(t)
	defer done()
	pushes := &fakeBranchPushes{}
	app.BranchPushes = pushes
	pushed := time.Now().Add(-time.Hour).Truncate(time.Second)
	repo := `"repository":{"full_name":"Acme/App","default_branch":"main","pushed_at":` + strconv.FormatInt(pushed.Unix(), 10) + `}`
	for _, body := range []string{
		`{"ref":"refs/heads/fix/12-x","after":"abc",` + repo + `}`,
		`{"ref":"refs/heads/fix/13-y","after":"abc",` + repo + `}`,
		`{"ref":"refs/heads/main","after":"abc",` + repo + `}`,
		`{"ref":"refs/tags/v1","after":"abc",` + repo + `}`,
		`{"ref":"refs/heads/fix/13-y","deleted":true,"after":"0000",` + repo + `}`,
	} {
		deliverOK(t, url, "push", body)
	}
	unsigned := `{"ref":"refs/heads/fix/14-z","after":"abc",` + repo + `}`
	if code := deliver(t, url, "push", unsigned, sign("wrong", unsigned)); code == http.StatusOK || code == http.StatusNoContent {
		t.Fatalf("a badly signed push was taken: %d", code)
	}
	want := map[string]time.Time{"acme/app fix/12-x": pushed}
	if got := pushes.saved(); !maps.EqualFunc(got, want, time.Time.Equal) {
		t.Errorf("saved pushes = %v, want %v", got, want)
	}
	// A store that fails doesn't fail the delivery.
	pushes.mu.Lock()
	pushes.fail = true
	pushes.mu.Unlock()
	deliverOK(t, url, "push", `{"ref":"refs/heads/fix/15-w","after":"abc",`+repo+`}`)
}

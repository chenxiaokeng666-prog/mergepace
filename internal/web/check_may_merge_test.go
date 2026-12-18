package web

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// fakeYes is the database's saved "may merge" results.
type fakeYes struct {
	mu       sync.Mutex
	rows     map[string]store.MergeYes // "repo#pr", lower-case
	failSave bool
	failRead bool
}

func yesKey(repo string, pr int) string { return strings.ToLower(repo) + "#" + strconv.Itoa(pr) }

func (f *fakeYes) SaveMergeYes(_ context.Context, repo string, pr int, head, settings string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failSave {
		return errors.New("database down")
	}
	if f.rows == nil {
		f.rows = map[string]store.MergeYes{}
	}
	f.rows[yesKey(repo, pr)] = store.MergeYes{Repo: repo, PR: pr, Head: head, Settings: settings, Posted: time.Now()}
	return nil
}

func (f *fakeYes) ForgetMergeYes(_ context.Context, repo string, pr int, head string, upTo time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if y, ok := f.rows[yesKey(repo, pr)]; ok && (head == "" || y.Head == head) && (upTo.IsZero() || !y.Posted.After(upTo)) {
		delete(f.rows, yesKey(repo, pr))
	}
	return nil
}

func (f *fakeYes) ForgetMergeYesExcept(_ context.Context, repo string, open []int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for k, y := range f.rows {
		if strings.EqualFold(y.Repo, repo) && !slices.Contains(open, y.PR) {
			delete(f.rows, k)
		}
	}
	return nil
}

func (f *fakeYes) list(repo string) []store.MergeYes {
	var out []store.MergeYes
	for _, y := range f.rows {
		if repo == "" || strings.EqualFold(y.Repo, repo) {
			out = append(out, y)
		}
	}
	slices.SortFunc(out, func(a, b store.MergeYes) int {
		if c := strings.Compare(strings.ToLower(a.Repo), strings.ToLower(b.Repo)); c != 0 {
			return c
		}
		return a.PR - b.PR
	})
	return out
}

func (f *fakeYes) MergeYesIn(_ context.Context, repo string, limit int) ([]store.MergeYes, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRead {
		return nil, errors.New("database down")
	}
	out := f.list(repo)
	return out[:min(limit, len(out))], nil
}

func (f *fakeYes) MergeYesAfter(_ context.Context, repo string, pr, limit int) ([]store.MergeYes, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failRead {
		return nil, errors.New("database down")
	}
	var out []store.MergeYes
	for _, y := range f.list("") {
		k := strings.ToLower(y.Repo)
		if k > repo || k == repo && y.PR > pr {
			out = append(out, y)
		}
	}
	return out[:min(limit, len(out))], nil
}

func (f *fakeYes) saved() []store.MergeYes {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.list("")
}

// A "may merge" result is saved before it is posted; when it can't be
// saved (the database is down or not connected), it isn't posted and
// nothing merges, so a change can always find it.
func TestMergeCheckSavesMayMerge(t *testing.T) {
	t.Parallel()
	app, h := approvedSite(t, true)
	fy := &fakeYes{}
	app.KeepMergeYes(func() MergeYesStore { return fy })
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := lastPosted(h); !strings.Contains(got, "completed success") {
		t.Fatalf("posted %q, want success", got)
	}
	if got := fy.saved(); len(got) != 1 || got[0].PR != 42 || got[0].Head == "" {
		t.Fatalf("saved %+v, want #42 on its head", got)
	}

	for name, db := range map[string]func() MergeYesStore{
		"save fails":    func() MergeYesStore { return &fakeYes{failSave: true} },
		"not connected": func() MergeYesStore { return nil },
	} {
		app, h := approvedSite(t, true)
		app.KeepMergeYes(db)
		if wait := app.runCheck(context.Background(), "acme/app", 42, 0); wait == 0 {
			t.Errorf("%s: no retry", name)
		}
		h.mu.Lock()
		posted := len(h.posted)
		h.mu.Unlock()
		if posted != 0 || len(merges(h)) != 0 {
			t.Errorf("%s: %d posted, merges %v; want none", name, posted, merges(h))
		}
	}
}

// A result that no longer says "may merge" forgets the saved one.
func TestMergeCheckForgetsMayMerge(t *testing.T) {
	t.Parallel()
	app, h := checkSite(t, "", "")
	fy := &fakeYes{}
	fy.SaveMergeYes(context.Background(), "acme/app", 42, "abc123", "")
	app.KeepMergeYes(func() MergeYesStore { return fy })
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if got := lastPosted(h); !strings.Contains(got, "in_progress") {
		t.Fatalf("posted %q, want in_progress", got)
	}
	if got := fy.saved(); len(got) != 0 {
		t.Fatalf("still saved: %+v", got)
	}
}

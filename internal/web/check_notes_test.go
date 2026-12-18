package web

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/mergepace/mergepace/internal/setupcheck"
)

// notedSaved is the database server copies share for the Setup checker's
// results (setupcheck.Saved), keeping notes as store.DB does: each fact's
// newer note wins, and a result with a zero Checked leaves the rows.
type notedSaved struct {
	mu    sync.Mutex
	m     map[string]setupcheck.Result
	saves int
}

func (s *notedSaved) SaveSetup(_ context.Context, res setupcheck.Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.saves++
	if s.m == nil {
		s.m = map[string]setupcheck.Result{}
	}
	k := strings.ToLower(res.Repo)
	old, ok := s.m[k]
	noted := old.Noted.Merge(res.Noted)
	if ok && old.Checked.After(res.Checked) {
		res = old
	}
	res.Noted = noted
	s.m[k] = res
	return nil
}

func (s *notedSaved) LoadSetup(_ context.Context, repo string) (setupcheck.Result, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	res, ok := s.m[strings.ToLower(repo)]
	return res, ok, nil
}

func (s *notedSaved) LoadSetups(ctx context.Context, repos []string) (map[string]setupcheck.Result, error) {
	out := map[string]setupcheck.Result{}
	for _, r := range repos {
		if res, ok, _ := s.LoadSetup(ctx, r); ok {
			out[strings.ToLower(r)] = res
		}
	}
	return out, nil
}

func (s *notedSaved) KeepSetup(context.Context, []string) error { return nil }

// noted is what was saved for repo.
func (s *notedSaved) noted(repo string) setupcheck.Noted {
	res, _, _ := s.LoadSetup(context.Background(), repo)
	return res.Noted
}

// How the check's last post went is noted where every server copy reads
// it (#1297): No when GitHub refused it, Yes once it posts again; the same
// answer on the next post isn't saved again; another copy's Setup checker
// reads it.
func TestMergeCheckNotesHowThePostWent(t *testing.T) {
	t.Parallel()

	app, h := checkSite(t, "", "")
	db := &notedSaved{}
	app.Setup = &setupcheck.Runner{Saved: db, Now: app.Now}
	h.mu.Lock()
	h.refuse = true
	h.mu.Unlock()
	if wait := app.runCheck(context.Background(), "acme/app", 42, 0); wait != checkOffFor {
		t.Fatalf("refused: wait %v, want %v", wait, checkOffFor)
	}
	if got := db.noted("acme/app").Posted(); got != setupcheck.No {
		t.Fatalf("refused: noted %v, want No", got)
	}
	other := &setupcheck.Runner{Saved: db}
	if got := other.Noted("acme/app").Posted(); got != setupcheck.No {
		t.Fatalf("another copy reads %v, want No", got)
	}
	h.mu.Lock()
	h.refuse = false
	h.mu.Unlock()
	app.queue().mu.Lock()
	clear(app.queue().off) // GitHub's refusal is over: try now
	app.queue().mu.Unlock()
	if wait := app.runCheck(context.Background(), "acme/app", 42, 0); wait != 0 {
		t.Fatalf("not posted (wait %v)", wait)
	}
	saves := db.saves
	if got := db.noted("acme/app").Posted(); got != setupcheck.Yes || saves != 2 {
		t.Fatalf("posted: noted %v after %d saves, want Yes after 2", got, saves)
	}
	app.queue().mu.Lock()
	app.queue().force.Put(checkKey("acme/app", 42), true)
	app.queue().mu.Unlock()
	if wait := app.runCheck(context.Background(), "acme/app", 42, 0); wait != 0 || db.saves != saves {
		t.Fatalf("posted again: wait %v, %d saves, want %d", wait, db.saves, saves)
	}
}

// refusedSetup is acme/app after GitHub refused its check: noted No,
// checks off on this copy.
func refusedSetup(t *testing.T) (*Server, *prHost, *notedSaved) {
	t.Helper()
	app, h := checkSite(t, "", "")
	db := &notedSaved{}
	app.Setup = &setupcheck.Runner{Saved: db, Now: app.Now}
	h.mu.Lock()
	h.refuse = true
	h.mu.Unlock()
	if wait := app.runCheck(context.Background(), "acme/app", 42, 0); wait != checkOffFor {
		t.Fatalf("refused: wait %v, want %v", wait, checkOffFor)
	}
	return app, h, db
}

// stillRefused fails unless the refusal stands: noted No on every copy,
// checks off, and the Required row refusing "Require it".
func stillRefused(t *testing.T, app *Server, db *notedSaved) {
	t.Helper()
	if got := db.noted("acme/app").Posted(); got != setupcheck.No {
		t.Fatalf("noted %v, want No", got)
	}
	if !app.checkOff("acme/app") {
		t.Fatal("checks are on again: requireMergeCheck would let the check be required")
	}
	other := &setupcheck.Runner{Saved: db}
	for _, r := range setupcheck.Rows(setupcheck.Facts{Installed: setupcheck.Yes, Require: setupcheck.RequireReady, CanPostCheck: other.Noted("acme/app").Posted()}) {
		if r.Key == setupcheck.KeyRequired && r.Problem != string(setupcheck.RequireChecksRefused) {
			t.Fatalf("Required row %q, want %q", r.Problem, setupcheck.RequireChecksRefused)
		}
	}
}

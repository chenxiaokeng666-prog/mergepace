package web

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/store"
)

// memPosted is a PostedCheckStore in memory, shared like the database.
type memPosted struct {
	mu   sync.Mutex
	rows map[string]store.PostedCheck
}

func (m *memPosted) SavePostedCheck(_ context.Context, c store.PostedCheck) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[strings.ToLower(c.Repo)+"#"+itoa(c.PR)] = c
	return nil
}

func (m *memPosted) PostedCheckOf(_ context.Context, repo string, pr int) (store.PostedCheck, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.rows[strings.ToLower(repo)+"#"+itoa(pr)]
	return c, ok, nil
}

// restartChecks empties the check queue's memory, as a new server copy.
func restartChecks(app *Server) {
	q := app.queue()
	q.mu.Lock()
	q.last = map[string]postedCheck{}
	q.answers = keptAnswers{}
	q.mu.Unlock()
}

func postCount(h *prHost) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.posted)
}

// After a restart, an unchanged result isn't posted again: what was posted
// last is read back from the database (#4008). Without a saved row it is.
func TestPostedCheckSavedAcrossRestart(t *testing.T) {
	t.Parallel()

	for _, saved := range []bool{true, false} {
		app, h := checkSite(t, "", "")
		if saved {
			db := &memPosted{rows: map[string]store.PostedCheck{}}
			app.KeepPostedChecks(func() PostedCheckStore { return db })
		}
		app.runCheck(context.Background(), "acme/app", 42, 0)
		if n := postCount(h); n != 1 {
			t.Fatalf("saved %v: first check posted %d times", saved, n)
		}
		restartChecks(app)
		app.runCheck(context.Background(), "acme/app", 42, 0)
		want := 2
		if saved {
			want = 1
		}
		if n := postCount(h); n != want {
			t.Fatalf("saved %v: after a restart posted %d times, want %d", saved, n, want)
		}
	}
}

// After a restart, a saved row never hides a changed result: the check
// posts again at once, with the new result (#4008).
func TestPostedCheckChangedAfterRestart(t *testing.T) {
	t.Parallel()

	app, h := checkSite(t, "", "")
	db := &memPosted{rows: map[string]store.PostedCheck{}}
	app.KeepPostedChecks(func() PostedCheckStore { return db })
	app.runCheck(context.Background(), "acme/app", 42, 0)
	if n := postCount(h); n != 1 {
		t.Fatalf("first check posted %d times, want 1", n)
	}
	if _, ok, _ := db.PostedCheckOf(context.Background(), "acme/app", 42); !ok {
		t.Fatal("no row saved after the first post")
	}

	restartChecks(app)
	h.mu.Lock()
	h.ci = "failure"
	h.mu.Unlock()
	app.runCheck(context.Background(), "acme/app", 42, 0)

	h.mu.Lock()
	posted := append([]string(nil), h.posted...)
	h.mu.Unlock()
	if len(posted) != 2 {
		t.Fatalf("after a restart with a changed result posted %d times, want 2: %q", len(posted), posted)
	}
	if posted[0] == posted[1] {
		t.Fatalf("second post repeats the first, want the changed result: %q", posted)
	}
}

// A check posted 2 hours before a restart, unchanged after it, isn't posted
// again; a changed one is; a forced one is (#4029).
func TestPostedCheckSavedOldAcrossRestart(t *testing.T) {
	t.Parallel()

	for _, mode := range []string{"same", "changed", "forced"} {
		app, h := checkSite(t, "", "")
		db := &memPosted{rows: map[string]store.PostedCheck{}}
		app.KeepPostedChecks(func() PostedCheckStore { return db })
		app.runCheck(context.Background(), "acme/app", 42, 0)
		db.mu.Lock()
		for k, c := range db.rows {
			c.Posted = c.Posted.Add(-2 * time.Hour)
			db.rows[k] = c
		}
		db.mu.Unlock()
		restartChecks(app)
		switch mode {
		case "changed":
			h.mu.Lock()
			h.ci = "failure"
			h.mu.Unlock()
		case "forced":
			q := app.queue()
			q.mu.Lock()
			q.force.Put(checkKey("acme/app", 42), true)
			q.mu.Unlock()
		}
		app.runCheck(context.Background(), "acme/app", 42, 0)
		want := 2
		if mode == "same" {
			want = 1
		}
		if n := postCount(h); n != want {
			t.Fatalf("%s: posted %d times, want %d", mode, n, want)
		}
	}
}

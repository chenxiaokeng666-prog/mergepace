package web

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stuck"
)

// savedOnce is a database's event_once table in memory: claims and reads
// (store.DB.ClaimEventOnce, SeenEventOnce), shared by every server copy
// that holds it. readErr fails every read.
type savedOnce struct {
	mu      sync.Mutex
	keys    map[string]bool
	readErr error
}

func (f *savedOnce) ClaimEventOnce(_ context.Context, repo, key string, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	k := strings.ToLower(repo) + "|" + key
	if f.keys == nil {
		f.keys = map[string]bool{}
	}
	if f.keys[k] {
		return false, nil
	}
	f.keys[k] = true
	return true, nil
}

func (f *savedOnce) SeenEventOnce(_ context.Context, repo, key string, _ time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.readErr != nil {
		return false, f.readErr
	}
	return f.keys[strings.ToLower(repo)+"|"+key], nil
}

func (f *savedOnce) has(repo, key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keys[strings.ToLower(repo)+"|"+key]
}

// claimOnly records events once but can't read a key back.
type claimOnly struct{ saved savedOnce }

func (c *claimOnly) ClaimEventOnce(ctx context.Context, repo, key string, now time.Time) (bool, error) {
	return c.saved.ClaimEventOnce(ctx, repo, key, now)
}

// The ci_stopped item says what Mergepace does about a stopped run: it
// runs it again once when ci.rerun_stopped_on_pulls is on and it hasn't,
// and says "Run it again." otherwise (#6227). "Already re-run" is read
// from the saved claim, so another copy's re-run or a restart counts, and
// a claim that can't be read counts as re-run (fail closed).
func TestStuckStoppedCISaysIfMergepaceReruns(t *testing.T) {
	t.Parallel()
	const on, again = "Mergepace runs it again once.", "Run it again."
	saved := func() *savedOnce {
		f := &savedOnce{}
		f.ClaimEventOnce(context.Background(), "acme/app", stoppedRerunHeadKey("ABC123"), time.Time{})
		return f
	}
	for name, c := range map[string]struct {
		setting, rerun bool
		db             EventOnce
		want, notWant  string
	}{
		"on, not re-run yet":                   {setting: true, want: on},
		"on, not re-run, saved":                {setting: true, db: &savedOnce{}, want: on},
		"off":                                  {want: "rerun_stopped_on_pulls: true", notWant: on},
		"on, already re-run by this copy":      {setting: true, rerun: true, want: again, notWant: on},
		"on, re-run saved by a copy or before": {setting: true, db: saved(), want: again, notWant: on},
		"on, saved answer unreadable":          {setting: true, db: &savedOnce{readErr: errors.New("down")}, want: again, notWant: on},
		"on, database that can't read keys":    {setting: true, db: &claimOnly{}, want: again, notWant: on},
		"on, database not connected":           {setting: true, db: &savedOnce{readErr: ErrNoDatabase}, want: on},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			app, _ := boardServer(t)
			now := time.Now()
			app.Router.Config.CI.RerunStoppedOnPulls = c.setting
			if c.db != nil {
				app.EventOnce = c.db
			}
			app.keepAnswer(mergeAnswer{Repo: "acme/app", PR: 2, Head: "abc123", Checked: now, CI: github.ChecksStopped,
				Decision: mergerule.Decision{Outcome: mergerule.Outcome{Kind: mergerule.ReviewerAgent}}})
			app.Events.Add(events.Event{Repo: "acme/app", Kind: events.MergeCheck, PR: 2, Detail: "in_progress", At: now.Add(-40 * time.Minute)})
			if c.rerun {
				app.Router.NoteStoppedRerun("acme/app", "abc123")
			}
			st := route.Status{InFlight: []route.InFlight{{Source: "PR #2", PR: 2}}}
			var got string
			for _, it := range app.stuckNow(context.Background(), "acme/app", st, nil) {
				if it.Kind == stuck.CIStopped {
					got = it.Why + " " + it.Fix
				}
			}
			if got == "" || !strings.Contains(got, c.want) || (c.notWant != "" && strings.Contains(got, c.notWant)) {
				t.Errorf("got %q, want %q and not %q", got, c.want, c.notWant)
			}
		})
	}
}

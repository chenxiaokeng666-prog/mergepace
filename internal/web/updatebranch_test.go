package web

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
)

// movedBranchHost is a dispatch host with one agent's pull request held
// only because main moved, whose branch GitHub would update, and saved
// settings set by change.
func movedBranchHost(t *testing.T, change func(st *settings.Settings)) *dispatchHost {
	t.Helper()
	h := newDispatchHost(t)
	h.app.Config.BranchUpdates, h.app.Router.Config.BranchUpdates = "on", "on"
	h.app.Settings = &settings.Store{Base: h.app.Config}
	if change != nil {
		if _, _, err := h.app.Settings.Update("acme/app", change); err != nil {
			t.Fatal(err)
		}
	}
	// The router reads the saved settings as the server does (ConfigFor).
	h.app.Router.ConfigFor = func(repo string) (config.Config, error) {
		return h.app.repoConfigSaved(context.Background(), repo)
	}
	h.set(func() {
		h.pulls = []string{agentPull(1, "h1", -time.Hour)}
		h.files = map[int]string{1: `[{"filename":"internal/web/a.go","status":"modified"}]`}
		h.bodies[1] = "Closes #11"
		h.updateStatus = map[int]int{1: http.StatusAccepted}
	})
	a := answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, true)
	a.base = "main"
	h.app.keepAnswer(a)
	h.app.noteFreshHeld(&mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}, "Waiting: main moved under this pull request", "why", "needs", true)
	return h
}

func (h *dispatchHost) updateCalls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.updates)
}

// The default is off (it writes a merge commit to the repository, so it is
// opt-in): no update-branch call, and the pull request is one for a
// builder, as before. Saving "off" for the repository turns it off even
// when the server's file says on.
func TestRepoFactsUpdateBranchOffByDefault(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name   string
		change func(st *settings.Settings)
		base   string
	}{
		{"default", nil, "off"},
		{"saved off", func(st *settings.Settings) { st.BranchUpdates = "off" }, "on"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := movedBranchHost(t, c.change)
			h.app.Settings.Base.BranchUpdates = c.base
			f := h.facts(t)
			if n := h.updateCalls(); n != 0 {
				t.Fatalf("update-branch calls: %d, want none", n)
			}
			if len(f.Conflicts) != 1 || f.Conflicts[0].PR != 1 || !f.Conflicts[0].Moved {
				t.Fatalf("conflicts: %+v", f.Conflicts)
			}
		})
	}
}

// Mergepace updates a branch itself only from the dispatcher's run and
// only while agents may start (#3856): in Watch only, while paused or
// while starting agents is paused, it writes nothing and the pull request
// stays one for a builder, which the same hold stops.
func TestRepoFactsUpdateBranchHeld(t *testing.T) {
	t.Parallel()

	until := dispatchNow.Add(time.Hour)
	for _, c := range []struct {
		name   string
		change func(st *settings.Settings)
	}{
		{"watch only", func(st *settings.Settings) { st.Mode = settings.ModeWatch }},
		{"paused", func(st *settings.Settings) {
			st.Paused = &settings.Pause{By: "alex", Since: dispatchNow.Add(-time.Minute), Until: until}
		}},
		{"starts paused", func(st *settings.Settings) { st.StartsPaused = true }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := movedBranchHost(t, c.change)
			f := h.facts(t)
			if n := h.updateCalls(); n != 0 {
				t.Fatalf("update-branch calls: %d, want none", n)
			}
			if len(f.Conflicts) != 1 || f.Conflicts[0].PR != 1 || !f.Conflicts[0].Moved {
				t.Fatalf("conflicts: %+v", f.Conflicts)
			}
		})
	}
}

// The Watch only sweep and a reviewer worker's work check read the same
// facts (repoFacts) and never update a branch, even in Full with nothing
// paused; the dispatcher's run then does.
func TestRepoFactsUpdateBranchOnlyFromDispatcher(t *testing.T) {
	t.Parallel()

	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	if _, err := h.app.repoFacts(context.Background(), "acme/app", false); err != nil {
		t.Fatal(err)
	}
	h.app.watchRepo(context.Background(), "acme/app")
	if n := h.updateCalls(); n != 0 {
		t.Fatalf("update-branch calls without the dispatcher: %d, want none", n)
	}
	f := h.facts(t)
	if n := h.updateCalls(); n != 1 {
		t.Fatalf("update-branch calls from the dispatcher: %d, want 1", n)
	}
	if len(f.Conflicts) != 0 {
		t.Fatalf("an updated branch needs no builder: %+v", f.Conflicts)
	}
}

// GitHub refuses the update (422) because the head moved: another server
// copy updated the branch, or someone pushed (#3908). The pull request is
// read again; a new head means nothing is left for a builder, and no
// "branch updated" event is recorded.
func TestRepoFactsUpdateBranchRefusedHeadMoved(t *testing.T) {
	t.Parallel()

	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	h.set(func() { h.updateStatus[1] = http.StatusUnprocessableEntity }) // the fake's pull now has head "x", not "h1"
	f := h.facts(t)
	if n := h.updateCalls(); n != 1 {
		t.Fatalf("update-branch calls: %d, want 1", n)
	}
	if len(f.Conflicts) != 0 {
		t.Fatalf("a branch that already moved needs no builder: %+v", f.Conflicts)
	}
	for _, e := range h.app.Events.Recent("acme/app", 10) {
		if e.Kind == events.BranchUpdated {
			t.Fatalf("recorded a branch update this copy didn't make: %+v", e)
		}
	}
}

// A refusal with the head unchanged still leaves the pull request to a
// builder, as before.
func TestRepoFactsUpdateBranchRefusedHeadSame(t *testing.T) {
	t.Parallel()

	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	h.set(func() {
		h.updateStatus[1] = http.StatusUnprocessableEntity
		h.counts = map[int]int{1: 1} // the fake's pull has head "h1"
	})
	f := h.facts(t)
	if len(f.Conflicts) != 1 || f.Conflicts[0].PR != 1 || !f.Conflicts[0].Moved {
		t.Fatalf("conflicts: %+v", f.Conflicts)
	}
}

// A failure that isn't a refusal (a 5xx here) is tried again by a later
// dispatcher run, after a wait that grows, and stops at the cap (#4006).
func TestRepoFactsUpdateBranchRetriesAfterServerError(t *testing.T) {
	t.Parallel()

	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	advance := h.movingClock()
	h.set(func() {
		h.updateStatus[1] = http.StatusBadGateway
		h.counts = map[int]int{1: 1} // the fake's pull keeps head "h1"
	})
	f := h.facts(t)
	if n := h.updateCalls(); n != 1 || len(f.Conflicts) != 1 {
		t.Fatalf("first run: %d calls, conflicts %+v; want 1 call and a builder's pull request", n, f.Conflicts)
	}
	// Too soon: no second call.
	h.facts(t)
	if n := h.updateCalls(); n != 1 {
		t.Fatalf("calls before the wait: %d, want 1", n)
	}
	// After the wait, GitHub works again.
	h.set(func() { h.updateStatus[1] = http.StatusAccepted })
	advance(branchRetryBase + time.Second)
	f = h.facts(t)
	if n := h.updateCalls(); n != 2 {
		t.Fatalf("calls after the wait: %d, want 2", n)
	}
	if len(f.Conflicts) != 0 {
		t.Fatalf("an updated branch needs no builder: %+v", f.Conflicts)
	}
}

// Tries per head stop at the cap, each after a longer wait.
func TestRepoFactsUpdateBranchRetryCap(t *testing.T) {
	t.Parallel()

	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	advance := h.movingClock()
	h.set(func() {
		h.updateStatus[1] = http.StatusBadGateway
		h.counts = map[int]int{1: 1} // the fake's pull keeps head "h1"
	})
	for i := 0; i < branchTriesMax+3; i++ {
		h.facts(t)
		// The decision and hold are kept fresh, as the merge rules check does.
		a := answer(1, "h1", github.ChecksPassing, mergerule.ReviewerAgent, true)
		a.base = "main"
		h.app.keepAnswer(a)
		h.app.noteFreshHeld(&mergeAnswer{Repo: "acme/app", PR: 1, Head: "h1"}, "Waiting: main moved under this pull request", "why", "needs", true)
		advance(branchRetryBase<<i + time.Second)
	}
	if n := h.updateCalls(); n != branchTriesMax {
		t.Fatalf("calls: %d, want the cap %d", n, branchTriesMax)
	}
}

// A refusal (422 with the head unchanged) is one try, however long we wait.
func TestRepoFactsUpdateBranchRefusalNotRetried(t *testing.T) {
	t.Parallel()

	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	advance := h.movingClock()
	h.set(func() {
		h.updateStatus[1] = http.StatusUnprocessableEntity
		h.counts = map[int]int{1: 1}
	})
	h.facts(t)
	advance(24 * time.Hour)
	h.facts(t)
	if n := h.updateCalls(); n != 1 {
		t.Fatalf("calls: %d, want 1", n)
	}
}

// After a restart (a new server copy on the same database), a branch
// Mergepace gave up on stays given up: no second update call, a builder's
// pull request as before, dated from the first copy's try (#4706).
func TestUpdateBranchGivenUpSurvivesRestart(t *testing.T) {
	t.Parallel()
	db := sharedDB(t)
	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	h.app.BranchPushes = db
	h.set(func() {
		h.updateStatus[1] = http.StatusUnprocessableEntity
		h.counts = map[int]int{1: 1} // the fake's pull keeps head "h1"
	})
	h.facts(t)
	if n := h.updateCalls(); n != 1 {
		t.Fatalf("first copy's update calls: %d, want 1", n)
	}

	h2 := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	h2.app.BranchPushes = db
	h2.set(func() { h2.counts = map[int]int{1: 1} })
	f := h2.facts(t)
	if n := h2.updateCalls(); n != 0 {
		t.Fatalf("update calls after a restart: %d, want none (given up)", n)
	}
	if len(f.Conflicts) != 1 || f.Conflicts[0].PR != 1 || !f.Conflicts[0].Moved {
		t.Fatalf("conflicts after a restart: %+v, want the pull request for a builder", f.Conflicts)
	}
	advance := h2.movingClock()
	advance(time.Hour)
	since, gaveUp := h2.app.branchGivenUp("acme/app", 1, "h1")
	if !gaveUp || !since.Equal(dispatchNow) {
		t.Fatalf("after a restart: given up %v since %v, want since the first copy's try %v", gaveUp, since, dispatchNow)
	}
}

// After a restart, a head whose try failed waits for its next try as
// saved, and keeps its count and first-try time (#4706).
func TestUpdateBranchTriesSurviveRestart(t *testing.T) {
	t.Parallel()
	db := sharedDB(t)
	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	h.app.BranchPushes = db
	h.set(func() {
		h.updateStatus[1] = http.StatusBadGateway
		h.counts = map[int]int{1: 1}
	})
	h.facts(t)

	h2 := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	h2.app.BranchPushes = db
	advance := h2.movingClock()
	h2.facts(t)
	if n := h2.updateCalls(); n != 0 {
		t.Fatalf("update calls before the saved wait ended: %d, want none", n)
	}
	advance(branchRetryBase + time.Second)
	h2.facts(t)
	if n := h2.updateCalls(); n != 1 {
		t.Fatalf("update calls after the wait: %d, want 1", n)
	}
	saved, err := db.BranchTries(context.Background(), "acme/app")
	if err != nil || len(saved) != 1 {
		t.Fatalf("saved tries: %+v %v", saved, err)
	}
	if got := saved[0]; got.Tries != 2 || !got.First.Equal(dispatchNow) || !got.Done || got.GaveUp {
		t.Fatalf("saved after the second try worked: %+v, want 2 tries, first at %v, done", got, dispatchNow)
	}
}

// failingBranchTries keeps branch pushes and tries, and fails every read
// of the tries, counting them.
type failingBranchTries struct {
	fakeBranchPushes
	mu    sync.Mutex
	reads int
}

func (f *failingBranchTries) SaveBranchTry(context.Context, string, store.BranchTry, time.Time) error {
	return nil
}

func (f *failingBranchTries) BranchTries(context.Context, string) ([]store.BranchTry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	return nil, errors.New("down")
}

// Saved tries that can't be read leave the head to be tried as before
// tries were saved, and are read again only after branchTriesReadAgain,
// not on every look (#4706).
func TestUpdateBranchTriesUnreadable(t *testing.T) {
	t.Parallel()
	h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
	bt := &failingBranchTries{}
	h.app.BranchPushes = bt
	advance := h.movingClock()
	if _, gaveUp := h.app.branchGivenUp("acme/app", 1, "h1"); gaveUp {
		t.Fatal("a head counted as given up with no tries read")
	}
	f := h.facts(t)
	if n := h.updateCalls(); n != 1 || len(f.Conflicts) != 0 {
		t.Fatalf("update calls %d, conflicts %+v: want the branch updated as before", n, f.Conflicts)
	}
	h.app.branchGivenUp("acme/app", 1, "h1")
	bt.mu.Lock()
	reads := bt.reads
	bt.mu.Unlock()
	if reads != 1 {
		t.Fatalf("reads before the wait: %d, want 1", reads)
	}
	advance(branchTriesReadAgain + time.Second)
	h.app.branchGivenUp("acme/app", 1, "h1")
	bt.mu.Lock()
	reads = bt.reads
	bt.mu.Unlock()
	if reads != 2 {
		t.Fatalf("reads after the wait: %d, want 2", reads)
	}
}

// syncBuf is a log sink safe for the server's goroutines.
type syncBuf struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// A 403 from Update branch (the App lacks Contents: Read and write) is
// kept apart from a 422 or a 5xx for that head: still one try, still a
// builder's pull request, and the log names the fix once per repository
// (#4497).
func TestUpdateBranchNoPermission(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		status int
		perm   bool
	}{
		{"403", http.StatusForbidden, true},
		{"422", http.StatusUnprocessableEntity, false},
		{"502", http.StatusBadGateway, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h := movedBranchHost(t, func(st *settings.Settings) { st.Mode = settings.ModeFull })
			buf := &syncBuf{}
			h.app.Log = slog.New(slog.NewTextHandler(buf, nil))
			advance := h.movingClock()
			h.set(func() {
				h.updateStatus[1] = c.status
				h.counts = map[int]int{1: 1}
			})
			f := h.facts(t)
			if len(f.Conflicts) != 1 {
				t.Fatalf("conflicts %+v: want a builder's pull request", f.Conflicts)
			}
			if got := h.app.branchNoPermissionFor("acme/app", 1, "h1"); got != c.perm {
				t.Fatalf("no permission = %v, want %v", got, c.perm)
			}
			if c.perm {
				advance(24 * time.Hour)
				h.facts(t)
				if n := h.updateCalls(); n != 1 {
					t.Fatalf("calls: %d, want 1", n)
				}
			}
			const fix = "The GitHub App can't update branches in acme/app: give it Contents: Read and write"
			if n := strings.Count(buf.String(), fix); (n == 1) != c.perm || n > 1 {
				t.Fatalf("fix logged %d times, want %v:\n%s", n, c.perm, buf.String())
			}
		})
	}
}

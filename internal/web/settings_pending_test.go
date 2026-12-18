package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
)

// The real database keeps the settings waiting for their levels.
var _ levelPendingStore = (*store.DB)(nil)

// pendingLevels is fakeLevels with the list of settings waiting for their
// levels, as store.DB keeps it: shared by every server copy using it, so a
// new Server on it is a restart.
type pendingLevels struct {
	*fakeLevels
	pmu      sync.Mutex
	rows     map[string]store.LevelPending
	seq      int64
	listFail bool // LevelsPending fails, as when the database can't be reached
	addFail  bool // AddLevelPending fails
	forFail  bool // LevelPendingFor fails
	// listCap, when set, cuts LevelsPending's list short at that many
	// rows, as store.MaxLevelPending does.
	listCap int
	// gone are the repositories with no saved row; at is when each row
	// was last changed (now, when set, is the clock: time.Now otherwise).
	gone map[string]bool
	at   map[string]time.Time
	now  func() time.Time
}

func (p *pendingLevels) AddLevelPending(_ context.Context, add store.LevelPending, merge func(was, add store.LevelPending) store.LevelPending) (store.LevelPending, bool, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if p.addFail {
		return store.LevelPending{}, false, errors.New("database down")
	}
	if p.rows == nil {
		p.rows = map[string]store.LevelPending{}
	}
	was, ok := p.rows[add.Repo]
	kept := add
	if ok {
		kept = merge(was, add)
	}
	kept.Repo = add.Repo
	kept = p.put(kept)
	return kept, !ok, nil
}

// put keeps r with a new seq; pmu is held.
func (p *pendingLevels) put(r store.LevelPending) store.LevelPending {
	p.seq++
	r.Seq = p.seq
	p.rows[r.Repo] = r
	if p.at == nil {
		p.at = map[string]time.Time{}
	}
	now := time.Now
	if p.now != nil {
		now = p.now
	}
	p.at[r.Repo] = now()
	p.fakeLevels.bump()
	return r
}

func (p *pendingLevels) LevelPendingFor(_ context.Context, name string) (store.LevelPending, bool, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if p.forFail {
		return store.LevelPending{}, false, errors.New("database down")
	}
	r, ok := p.rows[strings.ToLower(name)]
	return r, ok, nil
}

// sorted is the rows by name after after; pmu is held.
func (p *pendingLevels) sorted(after string) []store.LevelPending {
	var out []store.LevelPending
	for _, r := range p.rows {
		if r.Repo > after {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b store.LevelPending) int { return strings.Compare(a.Repo, b.Repo) })
	return out
}

func (p *pendingLevels) LevelsPending(context.Context) ([]store.LevelPending, bool, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if p.listFail {
		return nil, false, errors.New("database down")
	}
	out := p.sorted("")
	if p.listCap > 0 && len(out) > p.listCap {
		return out[:p.listCap], true, nil
	}
	return out, false, nil
}

func (p *pendingLevels) LevelsPendingAfter(_ context.Context, after string, n int) ([]store.LevelPending, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if p.listFail {
		return nil, errors.New("database down")
	}
	out := p.sorted(after)
	return out[:min(n, len(out))], nil
}

func (p *pendingLevels) RestoreLevelPending(_ context.Context, was store.LevelPending, seq int64) (store.LevelPending, bool, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if r, ok := p.rows[was.Repo]; !ok || r.Seq != seq {
		return store.LevelPending{}, false, nil
	}
	return p.put(was), true, nil
}

func (p *pendingLevels) DropLevelPendingGone(_ context.Context, name string, seq int64, before time.Time) (bool, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if r, ok := p.rows[name]; ok && r.Seq == seq && p.gone[name] && p.at[name].Before(before) {
		delete(p.rows, name)
		return true, nil
	}
	return false, nil
}

func (p *pendingLevels) DropLevelPending(_ context.Context, name string, seq int64) (bool, error) {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	if r, ok := p.rows[name]; ok && r.Seq == seq {
		delete(p.rows, name)
		return true, nil
	}
	return false, nil
}

func (p *pendingLevels) waiting() int {
	p.pmu.Lock()
	defer p.pmu.Unlock()
	return len(p.rows)
}

func (p *pendingLevels) setListFail(v bool) { p.pmu.Lock(); p.listFail = v; p.pmu.Unlock() }

// pendingCopy is a server copy on pl, reading levels when on says so, with
// a clock the test moves on by levelsCheckEvery (next).
func pendingCopy(t *testing.T, pl *pendingLevels, on bool) (app *Server, next func()) {
	t.Helper()
	_, app, _ = mergeSite(t)
	heldLevels(app) // acme/app's IDs
	app.UseLevels(func(context.Context) bool { return on }, func() LevelsStore { return pl })
	var later atomic.Int64
	app.Now = func() time.Time { return time.Now().Add(time.Duration(later.Load())) }
	return app, func() { later.Add(int64(levelsCheckEvery)) }
}

// A stricter mode a person picked while the repository's level couldn't be
// read reaches the level after a restart: it is kept in the database, and
// until the level has it nothing is decided on the level, the list of
// waiting settings included (fail closed). Two copies that both read it
// save it once.
func TestStricterModeOutlivesARestart(t *testing.T) {
	t.Parallel()

	pl := &pendingLevels{fakeLevels: &fakeLevels{version: 1}}
	before, _ := pendingCopy(t, pl, true)
	pl.setFail(true)
	by := heldBy{login: "octo", id: 7}
	if changed, err := before.setMode(context.Background(), "acme/app", by, settings.ModeHandOut, ""); err != nil || !changed {
		t.Fatalf("hand out while levels can't be read: %v %v", changed, err)
	}
	if pl.waiting() != 1 {
		t.Fatalf("%d waiting in the database, want 1", pl.waiting())
	}

	// The restart: two new copies on the same database, nothing in memory.
	a, nextA := pendingCopy(t, pl, true)
	b, _ := pendingCopy(t, pl, true)
	pl.setFail(false)
	pl.setListFail(true)
	if m, known := a.modeOf("acme/app"); known || m != settings.ModeWatch {
		t.Fatalf("mode while the waiting list can't be read = %s (%v), want not known", m, known)
	}
	pl.setListFail(false)
	nextA()
	ctx := context.Background()
	if !b.levelsFresh(ctx, pl) { // b has read the list too, before a brings it
		t.Fatal("b: levels not fresh")
	}
	if m, known := a.modeOf("acme/app"); !known || m != settings.ModeHandOut {
		t.Fatalf("mode after the restart = %s (%v), want Hand out work from the level", m, known)
	}
	if m, known := b.modeOf("acme/app"); !known || m != settings.ModeHandOut {
		t.Fatalf("mode on the other copy = %s (%v), want Hand out work", m, known)
	}
	saves := pl.savesMade()
	if len(saves) != 1 || saves[0].who != (store.Who{ID: "7", Login: "octo"}) || heldWritten(pl.fakeLevels)[levels.Mode] != settings.ModeHandOut {
		t.Fatalf("saves at the level: %+v", saves)
	}
	if pl.waiting() != 0 {
		t.Fatalf("%d still waiting once the level has it", pl.waiting())
	}
}

// Kept waiting for the level, the stricter of two saves is kept, and a
// save that fails takes back only what it added: a stricter save made
// before stays waiting.
func TestPendingKeepsTheStricter(t *testing.T) {
	t.Parallel()

	p := pendingHeld{mode: settings.ModeHandOut, agents: true, fewest: 2, most: 5}
	q := pendingHeld{mode: settings.ModeFull, agents: true, fewest: 3, most: 1, seq: 9}
	if got := p.merge(q); got.mode != settings.ModeHandOut || got.fewest != 1 || got.most != 1 || got.seq != 9 {
		t.Fatalf("merge = %+v", got)
	}
	if got := (pendingHeld{}).merge(pendingHeld{mode: settings.ModeWatch}); got.mode != settings.ModeWatch || got.agents {
		t.Fatalf("merge into nothing = %+v", got)
	}

	pl := &pendingLevels{fakeLevels: &fakeLevels{version: 1}}
	app, _ := pendingCopy(t, pl, false)
	ctx := context.Background()
	first, ok := app.recordPending(ctx, "acme/app", asServer, pendingHeld{mode: settings.ModeWatch})
	if !ok || !first.fresh {
		t.Fatalf("first: %+v %v", first, ok)
	}
	octo := heldBy{login: "octo", id: 7}
	second, ok := app.recordPending(ctx, "acme/app", octo, pendingHeld{mode: settings.ModeHandOut, agents: true, fewest: 1, most: 2})
	if !ok || second.fresh || second.held.mode != settings.ModeWatch || !second.held.agents {
		t.Fatalf("second: %+v %v", second, ok)
	}
	// The second save fails: the row and memory are as before it, Watch
	// only by Mergepace, without the second save's agents (#2858).
	app.dropPending(ctx, "acme/app", second)
	r, ok, _ := pl.LevelPendingFor(ctx, "acme/app")
	if !ok || r.Mode != settings.ModeWatch || r.Agents || !r.By.IsServer() || r.Seq == second.held.seq {
		t.Fatalf("after the second save failed: %+v %v, want Watch only by Mergepace still waiting", r, ok)
	}
	app.levels.mu.Lock()
	mem := app.levels.pending["acme/app"]
	app.levels.mu.Unlock()
	if mem != pendingFromStore(r) {
		t.Fatalf("memory after the second save failed: %+v, want %+v", mem, pendingFromStore(r))
	}

	// A save that fails after another add changed the row leaves the row
	// as it is: stricter, never looser.
	third, _ := app.recordPending(ctx, "acme/app", octo, pendingHeld{agents: true, fewest: 1, most: 1})
	stricter := func(was, add store.LevelPending) store.LevelPending {
		return pendingFromStore(was).merge(pendingFromStore(add)).toStore(add.Repo)
	}
	other, _, _ := pl.AddLevelPending(ctx, pendingHeld{mode: settings.ModeWatch, by: octo}.toStore("acme/app"), stricter)
	app.dropPending(ctx, "acme/app", third)
	if r, _, _ := pl.LevelPendingFor(ctx, "acme/app"); r != other || !r.Agents || r.Most != 1 {
		t.Fatalf("after a save failed over a newer add: %+v, want %+v", r, other)
	}

	pl.DropLevelPending(ctx, "acme/app", other.Seq)
	app.levels.mu.Lock()
	app.levels.pending = nil
	app.levels.mu.Unlock()
	fourth, _ := app.recordPending(ctx, "acme/app", asServer, pendingHeld{mode: settings.ModeWatch})
	app.dropPending(ctx, "acme/app", fourth)
	if pl.waiting() != 0 {
		t.Fatal("a failed save's own value stayed waiting")
	}
	app.levels.mu.Lock()
	n := len(app.levels.pending)
	app.levels.mu.Unlock()
	if n != 0 {
		t.Fatal("a failed save's own value stayed in memory")
	}
}

// A save that fails takes back only what it added in memory too, when the
// database couldn't take either save: what was waiting before stays.
func TestPendingFailedSaveInMemoryOnly(t *testing.T) {
	t.Parallel()

	pl := &pendingLevels{fakeLevels: &fakeLevels{version: 1}, addFail: true}
	app, _ := pendingCopy(t, pl, false)
	ctx := context.Background()
	first, _ := app.recordPending(ctx, "acme/app", asServer, pendingHeld{mode: settings.ModeWatch})
	second, _ := app.recordPending(ctx, "acme/app", asServer, pendingHeld{agents: true, fewest: 1, most: 1})
	app.dropPending(ctx, "acme/app", second)
	app.levels.mu.Lock()
	mem := app.levels.pending["acme/app"]
	app.levels.mu.Unlock()
	if mem != first.held {
		t.Fatalf("memory after the second save failed: %+v, want %+v", mem, first.held)
	}
}

// More repositories waiting than the list read (store.MaxLevelPending, or
// more than this copy keeps) still get their stricter settings before any
// decision: a repository the list leaves out is looked up first, and while
// it can't be, nothing is decided on its level (#2858).
func TestPendingPastTheListStillApplies(t *testing.T) {
	t.Parallel()

	for name, fill := range map[string]func(pl *pendingLevels){
		// The database says its list is cut short.
		"database cap": func(pl *pendingLevels) {
			pl.rows["acme/aaa"] = store.LevelPending{Repo: "acme/aaa", Mode: settings.ModeWatch, By: store.ServerWho, Seq: 1}
			pl.listCap = 1
		},
		// The list is longer than this copy keeps.
		"memory cap": func(pl *pendingLevels) {
			for i := range levelsCacheMax {
				k := fmt.Sprintf("acme/a%05d", i)
				pl.rows[k] = store.LevelPending{Repo: k, Mode: settings.ModeWatch, By: store.ServerWho, Seq: 1}
			}
		},
	} {
		pl := &pendingLevels{fakeLevels: &fakeLevels{version: 1}}
		before, _ := pendingCopy(t, pl, true)
		pl.setFail(true)
		if changed, err := before.setMode(context.Background(), "acme/app", heldBy{login: "octo", id: 7}, settings.ModeHandOut, ""); err != nil || !changed {
			t.Fatalf("%s: hand out while levels can't be read: %v %v", name, changed, err)
		}
		pl.setFail(false)
		pl.pmu.Lock()
		fill(pl)
		pl.forFail = true
		pl.pmu.Unlock()

		a, _ := pendingCopy(t, pl, true)
		if m, known := a.modeOf("acme/app"); known {
			t.Errorf("%s: mode while acme/app's waiting settings can't be looked up = %s, want not known", name, m)
		}
		pl.pmu.Lock()
		pl.forFail = false
		pl.pmu.Unlock()
		if m, known := a.modeOf("acme/app"); !known || m != settings.ModeHandOut {
			t.Errorf("%s: mode = %s (%v), want Hand out work from the level", name, m, known)
		}
		if heldWritten(pl.fakeLevels)[levels.Mode] != settings.ModeHandOut {
			t.Errorf("%s: the level didn't get Hand out work: %+v", name, pl.savesMade())
		}
		if _, ok, _ := pl.LevelPendingFor(context.Background(), "acme/app"); ok {
			t.Errorf("%s: still waiting once the level has it", name)
		}
	}
}

// A sweep goes through the waiting list a batch at a time, starting no
// sooner than levelsSweepEvery after this copy first reads levels: it
// brings each row it can to its level and removes it, removes a row whose
// repository is gone once levelsGoneAfter has passed, and keeps the rest
// (#2858).
func TestPendingSweep(t *testing.T) {
	t.Parallel()

	pl := &pendingLevels{fakeLevels: &fakeLevels{version: 1}}
	app, _ := pendingCopy(t, pl, true)
	var later atomic.Int64
	start := time.Now()
	clock := func() time.Time { return start.Add(time.Duration(later.Load())) }
	app.Now, pl.now = clock, clock
	app.levelsRepoOf = func(_ context.Context, name string, _ repoIDRead) (store.Repository, error) {
		if name != "acme/app" {
			return store.Repository{}, errors.New("not found")
		}
		return store.Repository{Host: "github.com", OwnerID: "5", RepoID: "9", OwnerLogin: "acme", Name: "acme/app"}, nil
	}
	ctx := context.Background()
	stricter := func(was, add store.LevelPending) store.LevelPending {
		return pendingFromStore(was).merge(pendingFromStore(add)).toStore(add.Repo)
	}
	for _, k := range []string{"acme/app", "acme/gone", "acme/kept"} {
		pl.AddLevelPending(ctx, pendingHeld{mode: settings.ModeWatch, by: asServer}.toStore(k), stricter)
	}
	// Enough rows the sweep needs a second batch.
	for i := range levelsSweepBatch {
		pl.AddLevelPending(ctx, pendingHeld{mode: settings.ModeWatch, by: asServer}.toStore(fmt.Sprintf("acme/z%02d", i)), stricter)
	}
	pl.pmu.Lock()
	pl.gone = map[string]bool{"acme/gone": true}
	pl.pmu.Unlock()

	if app.sweepPendingDue() {
		t.Fatal("swept at start")
	}
	later.Add(int64(levelsSweepEvery) - 1)
	if app.sweepPendingDue() {
		t.Fatal("swept before levelsSweepEvery")
	}

	app.sweepPending(ctx) // the first batch, too soon to count acme/gone as gone
	if _, ok, _ := pl.LevelPendingFor(ctx, "acme/app"); ok {
		t.Error("acme/app still waiting once the sweep brought it to its level")
	}
	if heldWritten(pl.fakeLevels)[levels.Mode] != settings.ModeWatch {
		t.Errorf("the sweep didn't bring Watch only to acme/app's level: %+v", pl.savesMade())
	}
	if _, ok, _ := pl.LevelPendingFor(ctx, "acme/gone"); !ok {
		t.Error("acme/gone removed before levelsGoneAfter")
	}
	app.levels.mu.Lock()
	after := app.levels.sweepAfter
	app.levels.mu.Unlock()
	if after == "" {
		t.Fatal("the first batch didn't leave where the next starts")
	}
	app.sweepPending(ctx) // the rest; the next starts over
	app.levels.mu.Lock()
	after = app.levels.sweepAfter
	app.levels.mu.Unlock()
	if after != "" {
		t.Fatalf("the sweep didn't start over past the end: %q", after)
	}

	later.Add(int64(levelsGoneAfter))
	if !app.sweepPendingDue() {
		t.Fatal("no sweep once levelsSweepEvery passed")
	}
	if app.sweepPendingDue() {
		t.Fatal("a second sweep while one is under way")
	}
	for {
		app.levels.mu.Lock()
		busy := app.levels.sweeping
		app.levels.mu.Unlock()
		if !busy {
			break
		}
		runtime.Gosched()
	}
	if _, ok, _ := pl.LevelPendingFor(ctx, "acme/gone"); ok {
		t.Error("acme/gone still waiting: its repository is gone")
	}
	if _, ok, _ := pl.LevelPendingFor(ctx, "acme/kept"); !ok {
		t.Error("acme/kept removed: its repository isn't gone, and its level doesn't have it")
	}
}

// A stricter value kept in this copy's memory only (the database couldn't
// take it) is never lost to the database's row: a later save sends it with
// its own, and a reload or another copy's change to the row is merged with
// it, not put in its place, so the level still gets it.
func TestPendingKeptInMemoryOnlyIsNotLost(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	octo := heldBy{login: "octo", id: 7}
	agents := pendingHeld{agents: true, fewest: 1, most: 2, by: octo}
	stricter := func(was, add store.LevelPending) store.LevelPending {
		return pendingFromStore(was).merge(pendingFromStore(add)).toStore(add.Repo)
	}
	for name, after := range map[string]func(app *Server, pl *pendingLevels, next func()){
		// This copy's own later save reaches the database.
		"later save": func(app *Server, pl *pendingLevels, next func()) {
			if _, ok := app.recordPending(ctx, "acme/app", octo, agents); !ok {
				t.Fatal("later save refused")
			}
			if r, ok, _ := pl.LevelPendingFor(ctx, "acme/app"); !ok || r.Mode != settings.ModeWatch || !r.Agents {
				t.Fatalf("row after the later save: %+v %v, want Watch only and agents", r, ok)
			}
			pl.bump()
			next()
			if !app.levelsFresh(ctx, pl) {
				t.Fatal("levels not fresh")
			}
		},
		// Another copy saves to the row, read here twice.
		"reloaded twice": func(app *Server, pl *pendingLevels, next func()) {
			pl.AddLevelPending(ctx, agents.toStore("acme/app"), stricter)
			for range 2 {
				next()
				if !app.levelsFresh(ctx, pl) {
					t.Fatal("levels not fresh")
				}
				pl.bump()
			}
		},
		// Another copy changes the row after this copy read it.
		"row changed": func(app *Server, pl *pendingLevels, next func()) {
			pl.AddLevelPending(ctx, agents.toStore("acme/app"), stricter)
			next()
			if !app.levelsFresh(ctx, pl) {
				t.Fatal("levels not fresh")
			}
			pl.AddLevelPending(ctx, pendingHeld{agents: true, fewest: 1, most: 1, by: octo}.toStore("acme/app"), stricter)
		},
	} {
		pl := &pendingLevels{fakeLevels: &fakeLevels{version: 1}}
		app, next := pendingCopy(t, pl, true)
		pl.pmu.Lock()
		pl.addFail = true
		pl.pmu.Unlock()
		if _, ok := app.recordPending(ctx, "acme/app", asServer, pendingHeld{mode: settings.ModeWatch}); !ok {
			t.Fatalf("%s: Watch only refused", name)
		}
		pl.pmu.Lock()
		pl.addFail = false
		pl.pmu.Unlock()
		after(app, pl, next)
		if m, known := app.modeOf("acme/app"); !known || m != settings.ModeWatch {
			t.Errorf("%s: mode = %s (%v), want Watch only from the level", name, m, known)
		}
		if heldWritten(pl.fakeLevels)[levels.Mode] != settings.ModeWatch {
			t.Errorf("%s: the level didn't get Watch only: %+v", name, pl.savesMade())
		}
	}
}

// A new repository's Small preset that waits for its level (#4553) keeps
// its Agent starts a day and Reviewers at once with agents at the same
// time: in the database, and at the level once it can be saved there, on
// any server copy. Two waiting values keep the lower of each.
func TestPendingPresetKeepsStartsAndReviewers(t *testing.T) {
	t.Parallel()

	p := pendingHeld{agents: true, fewest: 1, most: 2, starts: 10, reviewers: 2}
	if got := p.merge(pendingHeld{agents: true, fewest: 1, most: 3, starts: 24}); got.starts != 10 || got.reviewers != 2 {
		t.Fatalf("merge = %+v, want 10 starts and 2 reviewers", got)
	}
	if got := (pendingHeld{agents: true, starts: 24, reviewers: 3}).merge(p); got.starts != 10 || got.reviewers != 2 {
		t.Fatalf("merge = %+v, want the lower of each", got)
	}

	pl := &pendingLevels{fakeLevels: &fakeLevels{version: 1}}
	before, _ := pendingCopy(t, pl, true)
	ctx := context.Background()
	if done, err := before.Settings.StartNew("acme/app", newRepoBy, before.Now()); err != nil || !done {
		t.Fatalf("start new: %v %v", done, err)
	}
	small, _ := settings.UsageByKey(settings.NewRepoUsage)
	pl.setFail(true)
	before.heldToLevel(ctx, "acme/app", levels.Agents)
	r, ok, _ := pl.LevelPendingFor(ctx, "acme/app")
	if !ok || !r.Agents || r.Most != small.MaxAgents || r.Starts != small.DailyStarts || r.Reviewers != small.Reviewers {
		t.Fatalf("waiting = %+v %v, want the Small preset's agents, starts and reviewers", r, ok)
	}

	// Another copy (or a restart) brings all three to the level.
	pl.setFail(false)
	a, _ := pendingCopy(t, pl, true)
	if !a.flushPendingFrom(ctx, "acme/app", true) {
		t.Fatal("flush: not brought to the level")
	}
	got := heldWritten(pl.fakeLevels)
	if got[levels.StartBudget] != small.DailyStarts || got[levels.ReviewParallel] != small.Reviewers {
		t.Fatalf("at the level: %+v, want %d starts and %d reviewers", got, small.DailyStarts, small.Reviewers)
	}
	if pl.waiting() != 0 {
		t.Fatalf("%d still waiting once the level has them", pl.waiting())
	}
}

// #4718: a stricter value waiting for the repository's level (a save that
// couldn't reach it yet) is brought to the level by the next save of
// another How much row, not dropped by it.
func TestUsageSaveKeepsWaitingStricterValues(t *testing.T) {
	t.Parallel()
	u := newUsageSite(t, "admin")
	fl := heldLevels(u.app)
	pl := &pendingLevels{fakeLevels: fl}
	u.app.UseLevels(func(context.Context) bool { return true }, func() LevelsStore { return pl })
	fl.set(&fl.org, levelsOrg, levels.ReviewParallel, levels.Entry{Value: 3})
	u.app.LevelsChanged()
	// The page as it is before the stricter values wait.
	shown := u.version()
	ctx := context.Background()
	if _, ok := u.app.recordPending(ctx, "acme/app", asServer, pendingHeld{agents: true, fewest: 1, most: 8, starts: 2, reviewers: 1}); !ok {
		t.Fatal("the stricter values weren't kept waiting")
	}
	if pl.waiting() != 1 {
		t.Fatalf("%d waiting, want 1", pl.waiting())
	}
	// The stricter values reach the level with this save, so the page the
	// person pressed on (shown before them) is stale once: choose again.
	if code, _, body := u.post(url.Values{settings.UsageMost: {"6"}, "v": {shown}, "back": {"team"}}); code != http.StatusConflict {
		t.Fatalf("press on the page before the waiting values: %d, want 409\n%s", code, body)
	}
	if code, _, body := u.post(url.Values{settings.UsageMost: {"6"}, "v": {u.version()}, "back": {"team"}}); code != http.StatusSeeOther {
		t.Fatalf("press Most again: %d\n%s", code, body)
	}
	w := heldWritten(fl)
	if a, ok := w[levels.Agents].(levels.AgentRange); !ok || a.Most != 6 {
		t.Errorf("Most at the level = %v, want 6", w[levels.Agents])
	}
	if v := w[levels.ReviewParallel]; v != any(1) {
		t.Errorf("waiting Reviewers at once at the level = %v, want 1", v)
	}
	if v := w[levels.StartBudget]; v != any(2) {
		t.Errorf("waiting Agent starts a day at the level = %v, want 2", v)
	}
	if pl.waiting() != 0 {
		t.Errorf("%d still waiting once the level has them", pl.waiting())
	}
}

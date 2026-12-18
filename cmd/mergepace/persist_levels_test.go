package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	neturl "net/url"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/mergerule"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/web"
)

// fillRound runs the fill again while a run looked up names (one run takes
// at most 10,000), copying to memory during and after each run, and stops
// at a run that looked up none.
func TestFillRoundKeepsFillingUntilNoNamesAreLeft(t *testing.T) {
	t.Parallel()
	// In a bubble: each run takes fake time, long enough for copies during it.
	synctest.Test(t, func(t *testing.T) {
		left := 25000 // names without an ID
		runs := 0
		var copies atomic.Int32
		fill := func(ctx context.Context) (store.FillResult, error) {
			runs++
			n := min(left, 10000)
			left -= n
			time.Sleep(20 * time.Millisecond) // long enough for a copy during the run
			return store.FillResult{Names: n, Rows: int64(n)}, nil
		}
		copyIDs := func(ctx context.Context) (int, error) { copies.Add(1); return 1, nil }
		res, n, err := fillRound(context.Background(), fill, copyIDs, time.Millisecond)
		if err != nil {
			t.Fatal(err)
		}
		if runs != 3 || res.Names != 25000 || res.Rows != 25000 || left != 0 {
			t.Fatalf("%d runs, %+v, %d left; want 3 runs (the last taking fewer than a run can) and every name filled in", runs, res, left)
		}
		if c := copies.Load(); c <= 3 || n != int(c) {
			t.Fatalf("%d copies (%d rows), want more than one per run (during it too)", c, n)
		}
	})
}

// Skipped names don't stop the round while other names are filled in; a
// run that only skipped names, or a database error, ends it with the error.
func TestFillRoundStopsOnErrors(t *testing.T) {
	copyIDs := func(context.Context) (int, error) { return 0, nil }
	skipped := fmt.Errorf("%w (2 skipped)", store.ErrFillSkipped)
	runs := 0
	fill := func(context.Context) (store.FillResult, error) {
		runs++
		if runs == 1 {
			return store.FillResult{Names: fillRunNames - 2, Rows: fillRunNames - 2, Skipped: 2}, skipped
		}
		return store.FillResult{Skipped: 2}, skipped
	}
	res, _, err := fillRound(context.Background(), fill, copyIDs, time.Hour)
	if !errors.Is(err, store.ErrFillSkipped) || runs != 2 || res.Names != fillRunNames-2 || res.Skipped != 2 {
		t.Fatalf("skipped: %d runs, %+v, %v; want 2 runs ending with ErrFillSkipped", runs, res, err)
	}
	down := errors.New("database down")
	runs = 0
	fill = func(context.Context) (store.FillResult, error) {
		runs++
		return store.FillResult{Names: fillRunNames, Rows: 5}, down
	}
	if _, _, err := fillRound(context.Background(), fill, copyIDs, time.Hour); !errors.Is(err, down) || runs != 1 {
		t.Fatalf("database error: %d runs, %v; want 1 run ending with it", runs, err)
	}
}

// Names looked up whose rows can't be filled in (access keys saved under
// another code host) don't make the round run forever: a run that changed
// no row ends it, and so does a run that took fewer names than it can.
func TestFillRoundStopsWhenNoRowChanges(t *testing.T) {
	copyIDs := func(context.Context) (int, error) { return 0, nil }
	for _, c := range []struct {
		name string
		res  store.FillResult
	}{
		{"full run, no row changed", store.FillResult{Names: fillRunNames}},
		{"some names, no row changed", store.FillResult{Names: 1}},
		{"some names, rows changed", store.FillResult{Names: 3, Rows: 3}},
	} {
		runs := 0
		fill := func(context.Context) (store.FillResult, error) {
			runs++
			if runs > 5 {
				t.Fatalf("%s: still running after 5 runs", c.name)
			}
			return c.res, nil
		}
		if _, _, err := fillRound(context.Background(), fill, copyIDs, time.Hour); err != nil || runs != 1 {
			t.Fatalf("%s: %d runs, %v; want 1 run", c.name, runs, err)
		}
	}
}

// The copy moves each repository's saved settings to its level once; a
// repository the code host can't read is tried at each start and given up
// at its 10th failed try, with an audit entry, its old row kept as it was;
// then the copy is done and runs no more.
func TestLevelsCopy(t *testing.T) {
	t.Parallel()
	db := levelsDB(t, 1)[0]
	ctx := context.Background()
	base := levelsBase()
	app := settings.From("fabrikam/app", base)
	app.Label, app.MaxAgents, app.Host, app.RepoID = "ready", 4, "github.com", "200"
	rules := mergerule.Answers{AgentsMerge: mergerule.MergeSmall, Rest: mergerule.Outcome{Kind: mergerule.ReviewerAgent},
		Risky: mergerule.Outcome{Kind: mergerule.People, People: 1}, RiskyFiles: []string{"infra/**"}}.Lines()
	app.Merge = &rules
	putRow(t, db, app)
	same := settings.From("fabrikam/same", base)
	same.Host, same.RepoID = "github.com", "201"
	putRow(t, db, same)
	gone := settings.From("fabrikam/gone", base)
	gone.Label, gone.Host, gone.RepoID = "old", "github.com", "202"
	putRow(t, db, gone)
	f := &fakeRepos{repos: map[string]github.Repo{
		"fabrikam/app":  ghRepo(200, 100, "fabrikam/app", "Organization"),
		"fabrikam/same": ghRepo(201, 100, "fabrikam/same", "Organization"),
	}}
	c := newLevelsCopy(db, f)
	res, err := c.run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Ran || res.Done || res.Copied != 2 || res.Failed != 1 {
		t.Fatalf("first run = %+v", res)
	}
	want, err := levels.Copy(levels.Ref{Kind: levels.Repo, ID: "github.com:200", Name: "fabrikam/app"}, app, base)
	if err != nil {
		t.Fatal(err)
	}
	chain, err := db.ReadChain(ctx, store.Repository{Host: "github.com", OwnerID: "100", RepoID: "200", OwnerLogin: "fabrikam", Name: "fabrikam/app"})
	if err != nil {
		t.Fatal(err)
	}
	for s, e := range want.Settings {
		got := chain.Repo.Level.Settings[s]
		if !reflect.DeepEqual(got.Value, e.Value) {
			t.Errorf("%s stored %#v, want %#v", s, got.Value, e.Value)
		}
	}
	if len(chain.Repo.Level.Settings) != len(want.Settings) || len(want.Settings) == 0 {
		t.Errorf("stored %d settings, want %d", len(chain.Repo.Level.Settings), len(want.Settings))
	}
	if same, _ := db.ReadChain(ctx, store.Repository{Host: "github.com", OwnerID: "100", RepoID: "201", Name: "fabrikam/same"}); len(same.Repo.Level.Settings) != 0 {
		t.Errorf("a repository with the server's settings got %+v", same.Repo.Level.Settings)
	}
	for i := 2; i <= levelsCopyTries; i++ {
		res, err := c.run(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if res.Copied != 0 || res.Done != (i == levelsCopyTries) || res.GaveUp != map[bool]int{true: 1}[i == levelsCopyTries] {
			t.Fatalf("run %d = %+v", i, res)
		}
	}
	if n := f.readsOf("fabrikam/gone"); n != levelsCopyTries {
		t.Errorf("fabrikam/gone read %d times, want %d", n, levelsCopyTries)
	}
	if n := f.readsOf("fabrikam/app"); n != 1 {
		t.Errorf("fabrikam/app read %d times, want once", n)
	}
	audit, err := db.AuditFor(ctx, levels.Ref{Kind: levels.Repo, ID: "github.com:202"}, 10)
	if err != nil || len(audit) != 1 || audit[0].Level.Name != "fabrikam/gone" || audit[0].What != "settings copy given up" {
		t.Fatalf("fabrikam/gone's audit = %+v, %v; want the give-up entry", audit, err)
	}
	if row, ok, err := db.SettingsRow(ctx, "fabrikam/gone"); err != nil || !ok || row.Settings.Label != "old" || row.Version != 1 {
		t.Fatalf("old row = %+v %v %v; want kept as it was", row, ok, err)
	}
	if done, _ := db.LevelsCopied(ctx); !done {
		t.Fatal("levels_migration not written")
	}
	// The next start: done; only the given-up repository is tried again,
	// with no try counted, and it stays given up while it can't be read.
	res, err = c.run(ctx)
	if err != nil || !res.Done || !res.Ran || res.Retried != 1 || res.Copied != 0 || res.Failed != 0 {
		t.Fatalf("after done = %+v, %v", res, err)
	}
	if n := f.readsOf("fabrikam/gone"); n != levelsCopyTries+1 {
		t.Errorf("fabrikam/gone read %d times after done, want %d", n, levelsCopyTries+1)
	}
	if n := f.readsOf("fabrikam/app"); n != 1 {
		t.Errorf("fabrikam/app read %d times, want once", n)
	}
	if p, _ := db.LevelsCopyProgress(ctx); !p["fabrikam/gone"].GivenUp || p["fabrikam/gone"].Tries != levelsCopyTries {
		t.Fatalf("fabrikam/gone = %+v; want still given up, no try counted", p["fabrikam/gone"])
	}
}

// A repository given up before is tried again at a later start, once the
// copy is done, and copied when it can be read now: no longer given up,
// and its row is no longer read with its chain (#2838). One whose row
// this copy can't read isn't read from the code host at all and stays
// given up; nothing is read once none is left given up.
func TestLevelsCopyRetriesGivenUp(t *testing.T) {
	t.Parallel()
	dbs, url := levelsDBURL(t, 1)
	db := dbs[0]
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		if _, err := c.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	base := levelsBase()
	gone := settings.From("fabrikam/gone", base)
	gone.Label, gone.MaxAgents, gone.Host, gone.RepoID = "old", 1, "github.com", "202"
	putRow(t, db, gone)
	bad := settings.From("fabrikam/bad", base)
	bad.Host, bad.RepoID = "github.com", "203"
	putRow(t, db, bad)
	exec(`UPDATE repo_settings SET settings = settings || '{"colour":"red"}' WHERE repo = 'fabrikam/bad'`)
	for _, name := range []string{"fabrikam/gone", "fabrikam/bad"} {
		if _, gaveUp, err := db.LevelsCopyFailed(ctx, name, "", "the code host can't find it", 1); err != nil || !gaveUp {
			t.Fatalf("give up %s = %v, %v", name, gaveUp, err)
		}
	}
	if _, err := db.MarkLevelsCopied(ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
	r := store.Repository{Host: "github.com", OwnerID: "100", RepoID: "202", OwnerLogin: "fabrikam", Name: "fabrikam/gone"}
	if chain, err := db.ReadChain(ctx, r); err != nil || chain.Kept == nil || chain.Kept.Settings.Label != "old" {
		t.Fatalf("chain before = %+v, %v; want the given-up row kept", chain.Kept, err)
	}
	f := &fakeRepos{repos: map[string]github.Repo{
		"fabrikam/gone": ghRepo(202, 100, "fabrikam/gone", "Organization"),
		"fabrikam/bad":  ghRepo(203, 100, "fabrikam/bad", "Organization"),
	}}
	c := newLevelsCopy(db, f)
	res, err := c.run(ctx)
	if err != nil || !res.Done || !res.Ran || res.Retried != 1 || res.Copied != 1 {
		t.Fatalf("later start = %+v, %v; want fabrikam/gone copied", res, err)
	}
	if n := f.readsOf("fabrikam/bad"); n != 0 {
		t.Errorf("fabrikam/bad (unreadable row) read %d times from the code host", n)
	}
	p, _ := db.LevelsCopyProgress(ctx)
	if !p["fabrikam/gone"].Copied || p["fabrikam/gone"].GivenUp || !p["fabrikam/bad"].GivenUp {
		t.Fatalf("progress = %+v; want fabrikam/gone copied, fabrikam/bad still given up", p)
	}
	chain, err := db.ReadChain(ctx, r)
	if err != nil || chain.Kept != nil || chain.Repo.Level.Settings[levels.Label].Value != "old" {
		t.Fatalf("chain after = kept %+v, level %+v, %v; want the row at the level", chain.Kept, chain.Repo.Level.Settings, err)
	}
	// fabrikam/bad is still given up: its unreadable row is tried at each start.
	exec(`UPDATE levels_copy_tries SET copied_at = now(), given_up_at = NULL WHERE repo = 'fabrikam/bad'`)
	res, err = c.run(ctx)
	if err != nil || !res.Done || res.Ran {
		t.Fatalf("with none given up = %+v, %v; want nothing run", res, err)
	}
}

// Two server copies starting together copy once: the one that doesn't get
// the lock reads nothing and writes nothing.
func TestLevelsCopyTwoCopiesOnce(t *testing.T) {
	t.Parallel()
	dbs := levelsDB(t, 2)
	ctx := context.Background()
	st := settings.From("fabrikam/app", levelsBase())
	st.Label, st.Host, st.RepoID = "ready", "github.com", "200"
	putRow(t, dbs[0], st)
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f := &fakeRepos{repos: map[string]github.Repo{"fabrikam/app": ghRepo(200, 100, "fabrikam/app", "User")},
		before: func(ctx context.Context, repo string) error {
			once.Do(func() { close(started) })
			<-release
			return nil
		}}
	first := make(chan levelsCopyResult, 1)
	go func() {
		res, err := newLevelsCopy(dbs[0], f).run(ctx)
		if err != nil {
			t.Error(err)
		}
		first <- res
	}()
	<-started
	res, err := newLevelsCopy(dbs[1], f).run(ctx)
	if err != nil || res.Ran || res.Done {
		t.Fatalf("second copy = %+v, %v; want it to skip", res, err)
	}
	close(release)
	if res := <-first; !res.Ran || !res.Done || res.Copied != 1 {
		t.Fatalf("first copy = %+v", res)
	}
	if n := f.readsOf("fabrikam/app"); n != 1 {
		t.Errorf("read %d times, want once", n)
	}
	ref := levels.Ref{Kind: levels.Repo, ID: "github.com:200", Name: "fabrikam/app"}
	if h, err := dbs[1].History(ctx, ref, levels.Label); err != nil || len(h) != 1 {
		t.Errorf("label history = %+v, %v; want one copy", h, err)
	}
	if owner, _ := dbs[1].ReadChain(ctx, store.Repository{Host: "github.com", OwnerID: "100", RepoID: "200", Name: "fabrikam/app"}); owner.Org.Level.Ref.Name != "fabrikam" {
		t.Errorf("organization row = %+v", owner.Org.Level.Ref)
	}
}

// A copy cut off halfway (the server stopping, or the code host's rate
// limit) counts no failed try, and the next start completes it without
// copying again what was copied.
func TestLevelsCopyCutOffCompletes(t *testing.T) {
	t.Parallel()
	db := levelsDB(t, 1)[0]
	base := levelsBase()
	for i, name := range []string{"fabrikam/a", "fabrikam/b", "fabrikam/c"} {
		st := settings.From(name, base)
		st.Label, st.Host, st.RepoID = "ready", "github.com", strconv.Itoa(i+1)
		putRow(t, db, st)
	}
	f := &fakeRepos{repos: map[string]github.Repo{
		"fabrikam/a": ghRepo(1, 100, "fabrikam/a", "Organization"),
		"fabrikam/b": ghRepo(2, 100, "fabrikam/b", "Organization"),
		"fabrikam/c": ghRepo(3, 100, "fabrikam/c", "Organization"),
	}}
	ctx, cancel := context.WithCancel(context.Background())
	f.before = func(_ context.Context, repo string) error {
		if repo == "fabrikam/b" {
			cancel() // the server stops while reading the second
		}
		return nil
	}
	if _, err := newLevelsCopy(db, f).run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want cancelled", err)
	}
	bg := context.Background()
	p, _ := db.LevelsCopyProgress(bg)
	if !p["fabrikam/a"].Copied || p["fabrikam/b"].Tries != 0 || p["fabrikam/b"].Copied {
		t.Fatalf("progress after the cut = %+v", p)
	}
	// Then the rate limit: not the repository's fault, so not counted.
	f.before = nil
	f.errs = map[string]error{"fabrikam/b": &github.RateLimitError{Until: time.Now().Add(time.Hour)}}
	if _, err := newLevelsCopy(db, f).run(bg); err == nil {
		t.Fatal("no error at the rate limit")
	}
	if p, _ := db.LevelsCopyProgress(bg); p["fabrikam/b"].Tries != 0 {
		t.Fatalf("rate limit counted as a try: %+v", p["fabrikam/b"])
	}
	f.errs = nil
	res, err := newLevelsCopy(db, f).run(bg)
	if err != nil || !res.Done || res.Copied != 2 {
		t.Fatalf("next start = %+v, %v; want b and c copied, done", res, err)
	}
	if n := f.readsOf("fabrikam/a"); n != 1 {
		t.Errorf("fabrikam/a read %d times, want once", n)
	}
	if h, _ := db.History(bg, levels.Ref{Kind: levels.Repo, ID: "github.com:1"}, levels.Label); len(h) != 1 {
		t.Errorf("fabrikam/a's label written %d times, want once", len(h))
	}
}

// Settings saved for another repository than the one with the name now
// (or for one marked gone), or a row this version can't read, or an owner
// whose kind isn't known, are never copied: each is a failed try.
func TestLevelsCopyFailsClosed(t *testing.T) {
	t.Parallel()
	db := levelsDB(t, 1)[0]
	ctx := context.Background()
	base := levelsBase()
	other := settings.From("fabrikam/renamed", base)
	other.Label, other.Host, other.RepoID = "mine", "github.com", "999"
	putRow(t, db, other)
	gone := settings.From("fabrikam/gone", base)
	gone.Label, gone.Host, gone.RepoID = "mine", "github.com", settings.RepoIDGone
	putRow(t, db, gone)
	odd := settings.From("fabrikam/odd", base)
	odd.Label, odd.Host, odd.RepoID = "mine", "github.com", "7"
	putRow(t, db, odd)
	bad := settings.From("fabrikam/bad", base)
	bad.ClaimMinutes, bad.Host, bad.RepoID = 1, "github.com", "8"
	putRow(t, db, bad)
	elsewhere := settings.From("fabrikam/elsewhere", base)
	elsewhere.Label, elsewhere.Host, elsewhere.RepoID = "mine", "ghe.example.com", "9"
	putRow(t, db, elsewhere)
	f := &fakeRepos{repos: map[string]github.Repo{
		"fabrikam/renamed":   ghRepo(5, 100, "fabrikam/renamed", "Organization"),
		"fabrikam/gone":      ghRepo(6, 100, "fabrikam/gone", "Organization"),
		"fabrikam/odd":       ghRepo(7, 100, "fabrikam/odd", "Enterprise"),
		"fabrikam/bad":       ghRepo(8, 100, "fabrikam/bad", "Organization"),
		"fabrikam/elsewhere": ghRepo(9, 100, "fabrikam/elsewhere", "Organization"),
	}}
	res, err := newLevelsCopy(db, f).run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Copied != 0 || res.Done {
		t.Fatalf("run = %+v; want nothing copied", res)
	}
	p, _ := db.LevelsCopyProgress(ctx)
	for name, want := range map[string]string{
		"fabrikam/renamed":   "another repository has this name now",
		"fabrikam/gone":      "the repository these settings were saved for is gone",
		"fabrikam/odd":       "the code host didn't say whether an organization or an account owns it",
		"fabrikam/bad":       "its saved settings can't be read",
		"fabrikam/elsewhere": "another code host",
	} {
		if got := p[name]; got.Tries != 1 || got.Copied || !strings.Contains(got.LastError, want) {
			t.Errorf("%s: %+v, want one try: %s", name, got, want)
		}
	}
	if v, _ := db.SettingsVersion(ctx); v != 0 {
		t.Errorf("settings version = %d, want nothing written", v)
	}
}

// The switch ships off: the copy doesn't run and nothing reads levels, even
// with levels_migration done. Turned on, a copy reads levels only once it
// sees the copy done, and then stays on.
func TestLevelsSwitch(t *testing.T) {
	t.Parallel()
	if !levelsOn {
		t.Fatal("levelsOn ships on, with the pages moved to levels too (projects design, build step 6; #210)")
	}
	// A server copy whose switch is off (main sets it from levelsOn)
	// neither copies nor reads levels.
	f := &fakeRepos{}
	p := &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	p.isReady.Store(true)
	p.copyLevels(context.Background(), levelsCopy{host: "github.com", getRepo: f.get})
	if len(f.reads) != 0 {
		t.Fatal("the copy ran with the switch off")
	}
	done := func(context.Context) (bool, error) { return true, nil }
	if (&levelsSwitch{}).read(context.Background(), done) {
		t.Fatal("reads levels with the switch off")
	}
	if p.readLevels(context.Background()) {
		t.Fatal("this copy reads levels with the switch off")
	}
	answers := []struct {
		done bool
		err  error
	}{{false, nil}, {true, errors.New("database down")}, {true, nil}, {false, errors.New("database down")}}
	s := &levelsSwitch{on: true}
	for i, a := range answers {
		got := s.read(context.Background(), func(context.Context) (bool, error) { return a.done, a.err })
		if want := i >= 2; got != want {
			t.Fatalf("answer %d (%v, %v): read = %v, want %v", i, a.done, a.err, got, want)
		}
	}
	if (&levelsSwitch{on: true}).read(context.Background(), nil) {
		t.Fatal("reads levels without a database")
	}
}

// A row left from a rename (the old name, no repository ID once fillIDs
// has looked it up) is never copied onto the renamed repository's level,
// though the code host answers the old name with the renamed repository: it
// counts a failed try. A row with its ID whose name the code host gives
// otherwise now is copied under the current name. The store refuses a
// second name for one repository level too.
func TestLevelsCopyOldNameRow(t *testing.T) {
	t.Parallel()
	db := levelsDB(t, 1)[0]
	ctx := context.Background()
	base := levelsBase()
	live := settings.From("fabrikam/new", base)
	live.Label, live.Host, live.RepoID = "in-force", "github.com", "300"
	live.MaxAgents = 2
	putRow(t, db, live)
	old := settings.From("fabrikam/old", base)
	old.Label, old.MaxAgents = "stale", 9 // looser than the one in force
	putRow(t, db, old)
	moved := settings.From("fabrikam/before", base)
	moved.Label, moved.Host, moved.RepoID = "mine", "github.com", "301"
	putRow(t, db, moved)
	renamed := ghRepo(300, 100, "fabrikam/new", "Organization")
	f := &fakeRepos{repos: map[string]github.Repo{
		"fabrikam/new":    renamed,
		"fabrikam/old":    renamed, // the code host follows the rename
		"fabrikam/before": ghRepo(301, 100, "fabrikam/after", "Organization"),
	}}
	c := newLevelsCopy(db, f)
	res, err := c.run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Copied != 2 || res.Failed != 1 || res.Later != 0 || res.Done {
		t.Fatalf("run = %+v; want fabrikam/new and fabrikam/before copied, fabrikam/old failed, not done", res)
	}
	p, _ := db.LevelsCopyProgress(ctx)
	if got := p["fabrikam/old"]; got.Tries != 1 || got.Copied || !strings.Contains(got.LastError, "couldn't look up which repository") {
		t.Errorf("fabrikam/old = %+v, want one try and not copied", got)
	}
	chain, err := db.ReadChain(ctx, store.Repository{Host: "github.com", OwnerID: "100", RepoID: "300", OwnerLogin: "fabrikam", Name: "fabrikam/new"})
	if err != nil {
		t.Fatal(err)
	}
	if got := chain.Repo.Level.Settings[levels.Label].Value; got != "in-force" {
		t.Errorf("label = %#v, want the live row's", got)
	}
	ref := levels.Ref{Kind: levels.Repo, ID: "github.com:300", Name: "fabrikam/new"}
	if h, _ := db.History(ctx, ref, levels.Label); len(h) != 1 {
		t.Errorf("label written %d times, want once", len(h))
	}
	after, err := db.ReadChain(ctx, store.Repository{Host: "github.com", OwnerID: "100", RepoID: "301", OwnerLogin: "fabrikam", Name: "fabrikam/after"})
	if err != nil {
		t.Fatal(err)
	}
	if got := after.Repo.Level.Settings[levels.Label].Value; got != "mine" || after.Repo.Level.Ref.Name != "fabrikam/after" {
		t.Errorf("fabrikam/after = %#v (%q), want fabrikam/before's label under the current name", got, after.Repo.Level.Ref.Name)
	}
	// The store refuses it on its own too.
	lvl, err := levels.Copy(ref, old, base)
	if err != nil {
		t.Fatal(err)
	}
	repo := store.Repository{Host: "github.com", OwnerID: "100", RepoID: "300", OwnerLogin: "fabrikam", Name: "fabrikam/new"}
	if _, _, err := db.CopyRepoLevel(ctx, "fabrikam/old", repo, "organization", lvl); !errors.Is(err, store.ErrLevelCopiedFromAnother) {
		t.Fatalf("CopyRepoLevel(fabrikam/old) = %v, want ErrLevelCopiedFromAnother", err)
	}
	// Given up at its 10th try, then the copy is done.
	for i := 2; i <= levelsCopyTries; i++ {
		if _, err := c.run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if done, _ := db.LevelsCopied(ctx); !done {
		t.Fatal("levels_migration not written once fabrikam/old was given up")
	}
}

// Only definite answers count a try. A 401 or a network error affects
// every repository: it stops the run with no try counted, so restarts while
// the code host or the token is broken never give a repository up. A 5xx
// about one repository leaves it for the next start with no try, and the
// others go on. A 403 (an organization's SAML or IP allow list) or a 451
// about one repository counts a try for it, and the others go on.
func TestLevelsCopyTransientCountsNoTry(t *testing.T) {
	t.Parallel()
	db := levelsDB(t, 1)[0]
	ctx := context.Background()
	for i, name := range []string{"fabrikam/app", "fabrikam/zed"} {
		st := settings.From(name, levelsBase())
		st.Label, st.Host, st.RepoID = "ready", "github.com", strconv.Itoa(200+i)
		putRow(t, db, st)
	}
	f := &fakeRepos{repos: map[string]github.Repo{
		"fabrikam/app": ghRepo(200, 100, "fabrikam/app", "Organization"),
		"fabrikam/zed": ghRepo(201, 100, "fabrikam/zed", "Organization"),
	}}
	c := newLevelsCopy(db, f)
	for _, e := range []error{
		&github.Error{Status: 401, Path: "/repos/fabrikam/app"},
		&neturl.Error{Op: "Get", URL: "https://api.github.com/repos/fabrikam/app", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}},
	} {
		f.errs = map[string]error{"fabrikam/app": e}
		for range levelsCopyTries {
			if _, err := c.run(ctx); err == nil {
				t.Fatalf("%v: no error", e)
			}
		}
		if p, _ := db.LevelsCopyProgress(ctx); p["fabrikam/app"].Tries != 0 || p["fabrikam/app"].GivenUp || p["fabrikam/zed"].Copied {
			t.Fatalf("%v: progress %+v; want the run stopped, nothing counted", e, p)
		}
	}
	f.errs = map[string]error{"fabrikam/app": &github.Error{Status: 502, Path: "/repos/fabrikam/app"}}
	for range levelsCopyTries {
		res, err := c.run(ctx)
		if err != nil || res.Later != 1 || res.Done {
			t.Fatalf("502: %+v, %v; want fabrikam/app left for later", res, err)
		}
	}
	if p, _ := db.LevelsCopyProgress(ctx); p["fabrikam/app"].Tries != 0 || p["fabrikam/app"].GivenUp || !p["fabrikam/zed"].Copied {
		t.Fatalf("502: progress %+v; want no try for fabrikam/app, fabrikam/zed copied", p)
	}
	// A 502 for a row whose ID couldn't be looked up counts no try either.
	noID := settings.From("fabrikam/noid", levelsBase())
	noID.Label = "ready"
	putRow(t, db, noID)
	f.errs["fabrikam/noid"] = &github.Error{Status: 502, Path: "/repos/fabrikam/noid"}
	if res, err := c.run(ctx); err != nil || res.Later != 2 {
		t.Fatalf("502 without an ID: %+v, %v; want both left for later", res, err)
	}
	if p, _ := db.LevelsCopyProgress(ctx); p["fabrikam/noid"].Tries != 0 {
		t.Fatalf("502 without an ID counted a try: %+v", p["fabrikam/noid"])
	}
	f.errs = map[string]error{"fabrikam/noid": &github.Error{Status: 404, Path: "/repos/fabrikam/noid"}}
	if res, err := c.run(ctx); err != nil || res.Failed != 1 || res.Copied != 1 {
		t.Fatalf("404 without an ID: %+v, %v; want fabrikam/app copied, fabrikam/noid one try", res, err)
	}
	if done, _ := db.LevelsCopied(ctx); done {
		t.Fatal("levels_migration written while the code host wasn't answering")
	}
	if done, _ := db.LevelsCopied(ctx); done {
		t.Fatal("levels_migration written with fabrikam/noid still failing")
	}
}

// A 403 or a 451 about one repository is a refusal for it alone: it counts
// a try (and is given up at the 10th) while the others are copied.
func TestLevelsCopyRefusedRepoCountsTry(t *testing.T) {
	t.Parallel()
	for _, status := range []int{403, 451} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			t.Parallel()
			db := levelsDB(t, 1)[0]
			ctx := context.Background()
			for i, name := range []string{"fabrikam/a", "fabrikam/locked", "fabrikam/z"} {
				st := settings.From(name, levelsBase())
				st.Label, st.Host, st.RepoID = "ready", "github.com", strconv.Itoa(200+i)
				putRow(t, db, st)
			}
			f := &fakeRepos{repos: map[string]github.Repo{
				"fabrikam/a": ghRepo(200, 100, "fabrikam/a", "Organization"),
				"fabrikam/z": ghRepo(202, 100, "fabrikam/z", "Organization"),
			}, errs: map[string]error{"fabrikam/locked": &github.Error{Status: status, Path: "/repos/fabrikam/locked"}}}
			c := newLevelsCopy(db, f)
			res, err := c.run(ctx)
			if err != nil || res.Copied != 2 || res.Failed != 1 || res.Done {
				t.Fatalf("first run = %+v, %v; want fabrikam/a and fabrikam/z copied, fabrikam/locked one try", res, err)
			}
			for i := 2; i <= levelsCopyTries; i++ {
				if _, err := c.run(ctx); err != nil {
					t.Fatal(err)
				}
			}
			p, _ := db.LevelsCopyProgress(ctx)
			if !p["fabrikam/locked"].GivenUp || !strings.Contains(p["fabrikam/locked"].LastError, strconv.Itoa(status)) {
				t.Fatalf("fabrikam/locked = %+v; want given up", p["fabrikam/locked"])
			}
			if done, _ := db.LevelsCopied(ctx); !done {
				t.Fatal("levels_migration not written")
			}
			audit, err := db.AuditFor(ctx, levels.Ref{Kind: levels.Repo, ID: "github.com:201"}, 10)
			if err != nil || len(audit) != 1 || audit[0].What != "settings copy given up" {
				t.Fatalf("fabrikam/locked's audit = %+v, %v; want its give-up entry", audit, err)
			}
		})
	}
}

// The copy waits for fillIDs' first round, not for fillIDs to return: with
// one name whose lookup always fails, fillIDs keeps going, but the copy is
// told to start once every name was looked up; it copies the others and
// counts a try for the one left without an ID.
func TestFillIDsStartsCopyDespiteFailedLookup(t *testing.T) {
	t.Parallel()
	db := levelsDB(t, 1)[0]
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, name := range []string{"fabrikam/a", "fabrikam/locked"} {
		st := settings.From(name, levelsBase())
		st.Label = "ready"
		putRow(t, db, st)
	}
	lookedUp := make(chan struct{})
	p := &persister{app: &web.Server{}, log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now,
		idHost: "github.com", fillStartIn: time.Nanosecond, lookedUp: func() { close(lookedUp) },
		lookupID: func(ctx context.Context, repo string) (string, error) {
			if repo == "fabrikam/locked" {
				return "", &github.Error{Status: 403, Path: "/repos/fabrikam/locked"}
			}
			return "200", nil
		}}
	p.loaded, p.tokensRead = true, true
	p.conn.Store(db)
	filled := make(chan struct{})
	go func() {
		p.fillIDs(ctx)
		close(filled)
	}()
	select {
	case <-lookedUp:
	case <-filled:
		t.Fatal("fillIDs returned with a lookup still failing")
	}
	f := &fakeRepos{repos: map[string]github.Repo{"fabrikam/a": ghRepo(200, 100, "fabrikam/a", "Organization")},
		errs: map[string]error{"fabrikam/locked": &github.Error{Status: 403, Path: "/repos/fabrikam/locked"}}}
	res, err := newLevelsCopy(db, f).run(context.Background())
	if err != nil || res.Copied != 1 || res.Failed != 1 {
		t.Fatalf("copy = %+v, %v; want fabrikam/a copied, fabrikam/locked one try", res, err)
	}
	cancel()
	<-filled
}

// While the copy hasn't moved a repository with a saved row, its settings
// levels hold are read-only (levelsMoving); one without a row, or one the
// copy moved or gave up, isn't; once this copy sees the copy done, nothing
// is moving; with the switch off, nothing ever is.
func TestLevelsMoving(t *testing.T) {
	t.Parallel()
	db := levelsDB(t, 1)[0]
	ctx := context.Background()
	prefs := &settings.Store{Base: levelsBase()}
	for _, name := range []string{"fabrikam/app", "fabrikam/gone"} {
		st := settings.From(name, levelsBase())
		st.Label = "ready"
		if err := prefs.Set(st); err != nil {
			t.Fatal(err)
		}
	}
	p := &persister{app: &web.Server{Settings: prefs}, log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	moving := func(repo string) bool {
		t.Helper()
		m, err := p.levelsMoving(ctx, repo)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if moving("fabrikam/app") {
		t.Fatal("moving with the switch off")
	}
	p.levels.on = true
	if _, err := p.levelsMoving(ctx, "fabrikam/app"); err == nil {
		t.Fatal("no error without a database: a save must wait")
	}
	p.conn.Store(db)
	if !moving("fabrikam/app") || !moving("FABRIKAM/App") {
		t.Fatal("a saved row the copy hasn't moved isn't read-only")
	}
	if moving("fabrikam/new") {
		t.Fatal("a repository with no saved row is read-only")
	}
	if _, copied, err := db.CopyRepoLevel(ctx, "fabrikam/app", store.Repository{Host: "github.com", OwnerID: "100", RepoID: "200", OwnerLogin: "fabrikam", Name: "fabrikam/app"},
		"organization", levels.Level{Ref: levels.Ref{Kind: levels.Repo, ID: store.RepoKey("github.com", "200"), Name: "fabrikam/app"}}); err != nil || !copied {
		t.Fatalf("copy = %v, %v", copied, err)
	}
	if moving("fabrikam/app") {
		t.Fatal("still read-only once moved")
	}
	if _, _, err := db.LevelsCopyFailed(ctx, "fabrikam/gone", "", "gone", 1); err != nil {
		t.Fatal(err)
	}
	if moving("fabrikam/gone") {
		t.Fatal("still read-only once given up")
	}
	if _, err := db.MarkLevelsCopied(ctx, 1, "test"); err != nil {
		t.Fatal(err)
	}
	if err := prefs.Set(settings.From("fabrikam/later", levelsBase())); err != nil {
		t.Fatal(err)
	}
	if moving("fabrikam/later") {
		t.Fatal("read-only after the copy is done")
	}
}

// A given-up repository renamed since (RenameRepo moves its row, not its
// try) is still tried again at a later start, under its new name, and its
// try is then marked copied (#2838).
func TestLevelsCopyRetriesGivenUpAfterRename(t *testing.T) {
	t.Parallel()
	dbs, _ := levelsDBURL(t, 1)
	db := dbs[0]
	ctx := context.Background()
	st := settings.From("fabrikam/app", levelsBase())
	st.Label, st.Host, st.RepoID = "old", "github.com", "200"
	putRow(t, db, st)
	if _, gaveUp, err := db.LevelsCopyFailed(ctx, "fabrikam/app", "", "the code host can't find it", 1); err != nil || !gaveUp {
		t.Fatalf("give up = %v, %v", gaveUp, err)
	}
	if _, err := db.MarkLevelsCopied(ctx, 0, "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.RenameRepo(ctx, "github.com", "200", "fabrikam/app2"); err != nil {
		t.Fatal(err)
	}
	f := &fakeRepos{repos: map[string]github.Repo{"fabrikam/app2": ghRepo(200, 100, "fabrikam/app2", "Organization")}}
	res, err := newLevelsCopy(db, f).run(ctx)
	if err != nil || !res.Ran || res.Retried != 1 || res.Copied != 1 {
		t.Fatalf("later start = %+v, %v; want the renamed repository copied", res, err)
	}
	if p, _ := db.LevelsCopyProgress(ctx); !p["fabrikam/app"].Copied || p["fabrikam/app"].GivenUp {
		t.Fatalf("progress = %+v; want its try copied", p)
	}
	r := store.Repository{Host: "github.com", OwnerID: "100", RepoID: "200", OwnerLogin: "fabrikam", Name: "fabrikam/app2"}
	chain, err := db.ReadChain(ctx, r)
	if err != nil || chain.Kept != nil || chain.Repo == nil || chain.Repo.Level.Settings[levels.Label].Value != "old" {
		t.Fatalf("chain after = %+v, %v; want the row at the level", chain, err)
	}
}

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/levels"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
	"github.com/mergepace/mergepace/internal/web"
)

// #3500: the runs and jobs one server copy is told of by events are read
// by every copy from the database, as they were sent, with no call to
// GitHub; before the database is up every call fails, so GitHub is read.
func TestCIRunsDBSharedByCopies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	none := ciRunsDB{conn: func() *store.DB { return nil }, host: "github.com"}
	if err := none.SaveRuns(ctx, "acme/app", nil, true, time.Now()); err == nil {
		t.Fatal("no error saving before the database is up")
	}
	if _, _, err := none.LastEvents(ctx, "acme/app"); err == nil {
		t.Fatal("no error reading before the database is up")
	}

	t0 := time.Now().UTC().Truncate(time.Second)
	started := t0.Add(-4 * time.Minute)
	main := github.Run{ID: 5, RunAttempt: 1, Name: "ci", Path: ".github/workflows/ci.yml", HeadBranch: "main", HeadSHA: "abc1234",
		Event: "push", Status: "completed", Conclusion: "failure", HTMLURL: "https://github.com/acme/app/actions/runs/5",
		CreatedAt: t0.Add(-5 * time.Minute), RunStartedAt: &started, UpdatedAt: t0.Add(-time.Minute)}
	var calls atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		switch r.URL.Path {
		case "/repos/acme/app/actions/runs":
			json.NewEncoder(w).Encode(map[string]any{"workflow_runs": []github.Run{main}})
		case "/repos/acme/app/actions/runs/5/attempts/1/jobs":
			w.Write([]byte(`{"total_count":0,"jobs":[]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	p, _, _ := newPersister(t, url)
	var now atomic.Int64
	now.Store(t0.UnixNano())
	newCopy := func() *github.Client {
		c := &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Now: func() time.Time { return time.Unix(0, now.Load()).UTC() }}
		c.KeepRuns(ciRunsDB{conn: func() *store.DB { return p.db }, host: c.Host()})
		return c
	}
	first, second := newCopy(), newCopy()

	// The first copy reads GitHub once for each answer, which fills the
	// database.
	if _, err := first.BranchRuns(ctx, "acme", "app", "main", 10); err != nil {
		t.Fatal(err)
	}
	if _, err := first.RunnerWaits(ctx, "acme", "app", t0.Add(-30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	read := calls.Load()

	// The second copy gets the deliveries: a re-run of the run on main,
	// and its job queued.
	now.Add(int64(5 * time.Minute))
	rerun := main
	rerun.RunAttempt, rerun.Status, rerun.Conclusion, rerun.UpdatedAt = 2, "queued", "", t0.Add(4*time.Minute)
	if err := second.NoteRunEvent(ctx, "acme", "app", rerun); err != nil {
		t.Fatal(err)
	}
	queued := t0.Add(4 * time.Minute)
	if err := second.NoteJobEvent(ctx, "acme", "app", github.CIJob{ID: 50, RunID: 5, RunAttempt: 2, Status: "queued", CreatedAt: queued, StartedAt: &queued}); err != nil {
		t.Fatal(err)
	}

	// Past the backstop's reuse, the first copy reads them from the
	// database: no call.
	now.Add(int64(6 * time.Minute))
	runs, err := first.BranchRuns(ctx, "acme", "app", "main", 10)
	if err != nil || len(runs) != 1 {
		t.Fatalf("main's runs = %+v, %v", runs, err)
	}
	if r := runs[0]; r.RunAttempt != 2 || r.Status != "queued" || r.Conclusion != "" || r.Path != main.Path || r.HTMLURL != main.HTMLURL ||
		r.HeadSHA != "abc1234" || !r.CreatedAt.Equal(main.CreatedAt) || r.RunStartedAt == nil || !r.RunStartedAt.Equal(started) {
		t.Fatalf("main's run from the database = %+v", r)
	}
	waits, err := first.RunnerWaits(ctx, "acme", "app", t0.Add(-30*time.Minute))
	if err != nil || len(waits) != 1 || !waits[0].Created.Equal(queued) || !waits[0].Started.IsZero() {
		t.Fatalf("runner wait = %+v, %v; want the queued job", waits, err)
	}
	if calls.Load() != read {
		t.Fatalf("GitHub read %d more times, want none", calls.Load()-read)
	}
}

// #3895: a push one server copy is told of is kept in the database, so
// another copy (its own Client) reads main's runs from GitHub once when no
// run for the pushed head is kept, and so does a copy started after a
// restart. Once the push's run is kept the note is dropped, and the kept
// runs answer again with no call.
func TestCIPushSharedByCopies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	t0 := time.Now().UTC().Truncate(time.Second)
	run := func(id int64, branch, sha string, at time.Time) github.Run {
		return github.Run{ID: id, RunAttempt: 1, Name: "ci", HeadBranch: branch, HeadSHA: sha, Event: "push",
			Status: "completed", Conclusion: "success", CreatedAt: at, UpdatedAt: at}
	}
	var calls atomic.Int32
	var mu sync.Mutex
	mainRuns := []github.Run{run(1, "main", "aaa", t0.Add(-time.Hour))}
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/repos/acme/app/actions/runs" {
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		json.NewEncoder(w).Encode(map[string]any{"workflow_runs": mainRuns})
	}))
	t.Cleanup(srv.Close)
	setRuns := func(runs ...github.Run) {
		mu.Lock()
		defer mu.Unlock()
		mainRuns = runs
	}
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	p, _, _ := newPersister(t, url)
	var now atomic.Int64
	now.Store(t0.UnixNano())
	clock := func() time.Time { return time.Unix(0, now.Load()).UTC() }
	newCopy := func() *github.Client {
		// A long feed wait, so a busy runner can't end it before the database answers.
		c := &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Now: clock, FeedWait: 30 * time.Second}
		c.KeepRuns(ciRunsDB{conn: func() *store.DB { return p.db }, host: c.Host()})
		return c
	}
	first, second := newCopy(), newCopy()
	// Events keep arriving (another branch's runs), so the kept runs are
	// fresh throughout: only the push decides.
	other := int64(100)
	advance := func(d time.Duration) {
		t.Helper()
		now.Add(int64(d))
		other++
		if err := first.NoteRunEvent(ctx, "acme", "app", run(other, "other", "x", clock())); err != nil {
			t.Fatal(err)
		}
	}
	read := func(c *github.Client, calls0 int32, want ...string) {
		t.Helper()
		got, err := c.BranchRuns(ctx, "acme", "app", "main", 2)
		var shas []string
		for _, r := range got {
			shas = append(shas, r.HeadSHA)
		}
		if err != nil || !slices.Equal(shas, want) || calls.Load() != calls0 {
			t.Fatalf("BranchRuns = %v, %v with %d calls; want %v with %d", shas, err, calls.Load(), want, calls0)
		}
	}
	noted := func(sha string) {
		t.Helper()
		got, _, err := p.db.CIPush(ctx, first.Host(), "acme/app", "main")
		if err != nil || got != sha {
			t.Fatalf("push kept = %q, %v; want %q", got, err, sha)
		}
	}

	// Each copy fills its answer once.
	advance(0)
	read(first, 1, "aaa")
	read(second, 2, "aaa")

	// The first copy is told of a push of bbb; its run's deliveries never
	// come. The second copy, past EventsFresh, reads GitHub once.
	first.NotePush("acme", "app", "main", "bbb")
	noted("bbb")
	setRuns(run(2, "main", "bbb", clock()), run(1, "main", "aaa", t0.Add(-time.Hour)))
	advance(github.EventsFresh)
	read(second, 3, "bbb", "aaa")
	// bbb's run is kept now: the note is dropped, and neither copy reads
	// again (the first's own note finds the run kept).
	noted("")
	advance(time.Minute)
	read(second, 3, "bbb", "aaa")
	read(first, 3, "bbb", "aaa")

	// A push of ccc, then a restart: the new copy fills before the push is
	// EventsFresh old (no run for ccc yet), and once it is, reads GitHub
	// once for it, though its own memory never saw the push.
	first.NotePush("acme", "app", "main", "ccc")
	third := newCopy()
	advance(time.Minute)
	read(third, 4, "bbb", "aaa")
	noted("ccc")
	setRuns(run(3, "main", "ccc", clock()), run(2, "main", "bbb", t0))
	advance(github.EventsFresh)
	read(third, 5, "ccc", "bbb")
	noted("")
	// Steady: no more calls from any copy.
	advance(time.Minute)
	read(third, 5, "ccc", "bbb")
	read(second, 5, "ccc", "bbb")
	read(first, 5, "ccc", "bbb")
}

// Before the database is up, the calls of the database adapters answer the
// adapter's own "no database" error and never reach the database (#4153,
// #4188): the one embedded store.DB gives every adapter that. Called with
// empty arguments, a call may be refused earlier by the store itself (an
// empty list, an ID that isn't one); no call may panic or reach a
// database, and most must answer the adapter's error.
func TestAdaptersAnswerNoDatabaseBeforeItIsUp(t *testing.T) {
	t.Parallel()

	adapters := []struct {
		name string
		db   any
		want error
		most int // at least this many calls answer want
	}{
		{"launcherDB", launcherDB{&persister{}}, web.ErrNoDatabase, 150},
		{"notifyDB", notifyDB{&persister{}}, web.ErrNoDatabase, 150},
		{"agentsDB", agentsDB{followingDB(func() *store.DB { return nil }, errAgentsNotConnected)}, errAgentsNotConnected, 150},
		{"ownTasksDB", ownTasksDB{followingDB(func() *store.DB { return nil }, errNoDB)}, errNoDB, 150},
	}
	errType := reflect.TypeOf((*error)(nil)).Elem()
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()
	for _, a := range adapters {
		v := reflect.ValueOf(a.db)
		answered := 0
		for i := 0; i < v.NumMethod(); i++ {
			m, name := v.Method(i), v.Type().Method(i).Name
			if isPersisterMethod(name) {
				continue
			}
			mt := m.Type()
			if mt.NumIn() == 0 || mt.In(0) != ctxType || mt.NumOut() == 0 || mt.Out(mt.NumOut()-1) != errType {
				continue
			}
			args := make([]reflect.Value, mt.NumIn())
			args[0] = reflect.ValueOf(context.Background())
			for j := 1; j < len(args); j++ {
				args[j] = reflect.Zero(mt.In(j))
			}
			out := func() (out []reflect.Value) {
				defer func() {
					if r := recover(); r != nil {
						t.Errorf("%s.%s panicked before the database was up: %v", a.name, name, r)
					}
				}()
				return m.Call(args)
			}()
			if out == nil {
				continue
			}
			if err, _ := out[len(out)-1].Interface().(error); errors.Is(err, a.want) {
				answered++
			}
		}
		if answered < a.most {
			t.Errorf("%s: only %d calls answered %v before the database was up, want at least %d", a.name, answered, a.want, a.most)
		}
	}
}

// isPersisterMethod: a launcherDB or notifyDB also has the persister's own
// methods, which are not calls of the database.
func isPersisterMethod(name string) bool {
	if _, ok := reflect.TypeOf(&store.DB{}).MethodByName(name); ok {
		return false
	}
	_, ok := reflect.TypeOf(&persister{}).MethodByName(name)
	return ok
}

func TestRanSinceCantBeToldWithoutADatabase(t *testing.T) {
	t.Parallel()
	none := ciRunsDB{conn: func() *store.DB { return nil }, host: "github.com"}
	if ran, known := none.ranSince(context.Background(), "acme/app", "main", time.Now()); ran || known {
		t.Fatalf("ran %v known %v with no database, want neither", ran, known)
	}
}

// A push run counts as tests in CI only on the default branch (#4259): a
// push to a feature branch doesn't make the tests look present.
func TestRanSinceCountsTheDefaultBranchOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	t0 := time.Now().UTC().Truncate(time.Second)
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	p, _, _ := newPersister(t, url)
	c := ciRunsDB{conn: func() *store.DB { return p.db }, host: "github.com"}
	feature := github.Run{ID: 7, RunAttempt: 1, Name: "ci", HeadBranch: "feature", HeadSHA: "abc1234", Event: "push",
		Status: "completed", Conclusion: "success", CreatedAt: t0.Add(-time.Hour), UpdatedAt: t0.Add(-time.Hour)}
	if err := c.SaveRuns(ctx, "acme/app", []github.Run{feature}, true, t0); err != nil {
		t.Fatal(err)
	}
	since := t0.Add(-24 * time.Hour)
	if ran, known := c.ranSince(ctx, "acme/app", "main", since); ran || !known {
		t.Fatalf("a push to a feature branch: ran %v known %v, want not ran, known", ran, known)
	}
	onMain := feature
	onMain.ID, onMain.HeadBranch = 8, "main"
	if err := c.SaveRuns(ctx, "acme/app", []github.Run{onMain}, true, t0); err != nil {
		t.Fatal(err)
	}
	if ran, known := c.ranSince(ctx, "acme/app", "main", since); !ran || !known {
		t.Fatalf("a push to main: ran %v known %v, want ran", ran, known)
	}
}

// Audit entries past store.AuditKeep are deleted by the hourly prune
// (#5083): once an hour, not on every flush, and again at the next flush
// after a failing delete, which doesn't stop the other prunes.
func TestFlushPrunesOldAudit(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p, _, _ := newPersister(t, url)
	clock := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	p.now = func() time.Time { return clock }
	p.load(ctx)
	p.conn.Store(p.db)
	addOld := func() {
		sqlExec(t, url, `INSERT INTO audit (at, by_login, what) VALUES ('`+clock.Add(-store.AuditKeep-time.Hour).Format(time.RFC3339)+`', 'octo', 'old'),
			('`+clock.Add(-time.Hour).Format(time.RFC3339)+`', 'octo', 'new')`)
	}
	// A change of an account's sign-in methods is kept as long (#5331).
	sqlExec(t, url, `INSERT INTO accounts (id, display_name, created) VALUES (1, 'octo', now())`)
	sqlExec(t, url, `INSERT INTO account_changes (account_id, kind, method, display, at) VALUES
		(1, 'linked', 'GitHub', 'old', '`+clock.Add(-store.AuditKeep-time.Hour).Format(time.RFC3339)+`'),
		(1, 'linked', 'GitHub', 'new', '`+clock.Add(-time.Hour).Format(time.RFC3339)+`')`)
	count := func() int {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		var n int
		if err := c.QueryRow(ctx, `SELECT count(*) FROM audit WHERE what = 'old'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	addOld()
	p.flush(ctx)
	if n := count(); n != 0 || !p.prunedAudit.Equal(clock) {
		t.Fatalf("after the first flush: %d old entries, pruned at %v", n, p.prunedAudit)
	}
	if changes := func() []string {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		rows, _ := c.Query(ctx, `SELECT display FROM account_changes ORDER BY at`)
		list, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return list
	}(); len(changes) != 1 || changes[0] != "new" {
		t.Fatalf("account changes after the first flush: %v; want only the new one", changes)
	}
	// Within the hour nothing is deleted again.
	addOld()
	clock = clock.Add(pruneEvery - time.Minute)
	p.flush(ctx)
	if n := count(); n != 1 {
		t.Fatalf("a flush within the hour deleted again: %d old entries left", n)
	}
	// An hour on, a failing delete is noted and doesn't stop the others.
	clock = clock.Add(2 * time.Minute)
	sqlExec(t, url, `ALTER TABLE audit RENAME TO audit_off`)
	p.flush(ctx)
	sqlExec(t, url, `ALTER TABLE audit_off RENAME TO audit`)
	if p.prunedAudit.Equal(clock) || !p.pruned.Equal(clock) || !p.prunedDropped.Equal(clock) {
		t.Fatalf("after a failing delete: audit %v, approvals %v, dropped %v (now %v)", p.prunedAudit, p.pruned, p.prunedDropped, clock)
	}
	// The next flush tries again, without waiting an hour.
	p.flush(ctx)
	if n := count(); n != 0 || !p.prunedAudit.Equal(clock) {
		t.Fatalf("after the retry: %d old entries, pruned at %v", n, p.prunedAudit)
	}
}

// #5126: a save that queues a recheck kicks this copy's rechecker; in
// requests mode that wakes the recheck job, so it runs at the next tick or
// request rather than at its pace. Before main sets the rechecker, a kick
// does nothing.
func TestKickRechecksWakesTheJobInRequestsMode(t *testing.T) {
	t.Parallel()
	p := &persister{}
	p.kickRechecks() // no rechecker yet
	woke := 0
	p.rechecker.Store(&levels.Rechecker{Requests: true, Wake: func() { woke++ }})
	p.kickRechecks()
	if woke != 1 {
		t.Fatalf("the kick woke the recheck job %d times, want 1", woke)
	}
}

// The task texts the router reads carry who approved each and when, so a
// writer's edit the cached task list hasn't read yet isn't held (#5374);
// with no database every read fails (the router holds them all).
func TestTaskTextsDBCarriesApproval(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	if _, err := (taskTextsDB{func() *store.DB { return nil }}).TaskTexts(ctx, "acme/app", []string{"#1"}); err == nil {
		t.Fatal("read with no database; want an error")
	}
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	d := taskTextsDB{func() *store.DB { return db }}
	at := time.Date(2026, 11, 30, 9, 0, 0, 0, time.UTC)
	host := at.Add(-time.Minute) // the git host's time of the text (#5503)
	if err := d.ApproveTaskText(ctx, "acme/app", "#1", "k", "octo", at, host); err != nil {
		t.Fatal(err)
	}
	got, err := d.TaskTexts(ctx, "acme/app", []string{"#1"})
	if err != nil {
		t.Fatal(err)
	}
	if r := got["#1"]; r.Approved != "k" || r.ApprovedBy != "octo" || !r.ApprovedAt.Equal(at) || !r.ApprovedHostAt.Equal(host) || r.Held {
		t.Fatalf("read %+v", r)
	}
}

// #5656: the wired server keeps hidden Needs you items in the database:
// before it is up a hide fails and a read is an error (the row shows);
// once up, what one server copy hid another reads, after a restart too.
func TestNeedsHiddenWiredToTheDatabase(t *testing.T) {
	url := freshDB(t)
	p, _, app := newPersister(t, url)
	useDatabase(app, p)
	if app.NeedsHidden == nil {
		t.Fatal("NeedsHidden isn't wired")
	}
	ctx := context.Background()
	now := time.Date(2026, 12, 5, 9, 0, 0, 0, time.UTC)
	if err := app.NeedsHidden.HideNeedsYou(ctx, "acme/app", "risky_new", []string{".env*"}, "octo", now); !errors.Is(err, errNoDB) {
		t.Fatalf("hide before the database is up: %v, want errNoDB", err)
	}
	if _, err := app.NeedsHidden.NeedsYouHidden(ctx, "acme/app", "risky_new"); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
	p.conn.Store(p.db)
	if err := app.NeedsHidden.HideNeedsYou(ctx, "acme/app", "risky_new", []string{".env*"}, "octo", now); err != nil {
		t.Fatal(err)
	}
	p2, _, app2 := newPersister(t, url)
	useDatabase(app2, p2)
	p2.conn.Store(p2.db)
	if got, err := app2.NeedsHidden.NeedsYouHidden(ctx, "Acme/App", "risky_new"); err != nil || !slices.Equal(got, []string{".env*"}) {
		t.Fatalf("read by another copy: %v %v", got, err)
	}
}

// The merge train's saved state is the database's (#5986): the merge holds
// store takes a train's number, saves it, reads it back and saves why a
// pull request left it, so a server with the real store runs trains. Before
// the database is connected every call fails (no train runs).
func TestMergeHoldsDBKeepsTheMergeTrain(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	p, _, _ := newPersister(t, url)
	var ts web.MergeTrainStore = mergeHoldsDB{func() *store.DB { return p.db }}
	t0 := time.Now().UTC().Truncate(time.Second)

	n, ok, err := ts.StartMergeTrain(ctx, "acme/app", t0, t0.Add(-time.Hour))
	if err != nil || !ok || n <= 0 {
		t.Fatalf("start = %d, %v, %v; want a train number", n, ok, err)
	}
	sha := strings.Repeat("a", 40)
	train := store.MergeTrain{Number: n, State: store.MergeTrainTesting, Branch: "mergepace/train/1", BaseBranch: "main", Base: sha, Head: sha,
		Pulls: []store.MergeTrainPull{{PR: 1, Head: sha}, {PR: 2, Head: sha}}, Started: t0, Updated: t0}
	if err := ts.SaveMergeTrain(ctx, "acme/app", train, t0); err != nil {
		t.Fatal(err)
	}
	got, running, err := ts.MergeTrainRunning(ctx, "acme/app")
	if err != nil || !running || got.Number != n || len(got.Pulls) != 2 {
		t.Fatalf("running = %+v, %v, %v; want train %d of 2 pull requests", got, running, err, n)
	}
	left := store.MergeTrainLeft{PR: 3, Head: sha, Why: "conflicts with #1 in the train", At: t0}
	if err := ts.SaveMergeTrainLeft(ctx, "acme/app", left, t0.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	out, err := ts.MergeTrainLeftOut(ctx, "acme/app", t0.Add(-time.Hour))
	if err != nil || len(out) != 1 || out[0].PR != 3 || out[0].Why != left.Why {
		t.Fatalf("left out = %+v, %v; want #3", out, err)
	}
	if err := ts.EndMergeTrain(ctx, "acme/app", n, "landed", t0); err != nil {
		t.Fatal(err)
	}
	if _, running, _ := ts.MergeTrainRunning(ctx, "acme/app"); running {
		t.Error("the train still runs after it ended")
	}

	var none web.MergeTrainStore = mergeHoldsDB{func() *store.DB { return nil }}
	if _, ok, err := none.StartMergeTrain(ctx, "acme/app", t0, t0); err == nil || ok {
		t.Errorf("start without a database = %v, %v; want an error", ok, err)
	}
	if err := none.SaveMergeTrainLeft(ctx, "acme/app", left, t0); err == nil {
		t.Error("saving a leaving without a database worked")
	}
}

// #6042: a repository's own most open tasks reaches the task list: at 2 the
// third task is refused with the list-full error, and another repository
// keeps the default.
func TestOwnTaskSourcesUseTheRepositorysMostOpen(t *testing.T) {
	p, leases, app := newPersister(t, freshDB(t))
	app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
	p.conn.Store(p.db)
	srcs := ownTaskSources(app.Router, app.Events, ownTasksDB{p.db}, func(repo string) int {
		if repo == "acme/app" {
			return 2
		}
		return 0
	})
	b := srcs[1].(*route.Builtin)
	ctx := context.Background()
	for i := 1; i <= 2; i++ {
		if _, err := b.Put(ctx, "acme/app", "octo", route.TaskInput{Ref: fmt.Sprint("T-", i), Title: "task"}); err != nil {
			t.Fatalf("task %d: %v", i, err)
		}
	}
	if _, err := b.Put(ctx, "acme/app", "octo", route.TaskInput{Ref: "T-3", Title: "task"}); err == nil || !strings.Contains(err.Error(), "already has 2 open tasks") {
		t.Fatalf("the third task: %v, want the list-full error", err)
	}
	if _, err := b.Put(ctx, "acme/other", "octo", route.TaskInput{Ref: "T-3", Title: "task"}); err != nil {
		t.Fatalf("another repository: %v", err)
	}
}

// #6052: each page's saved data is the database's: before it is connected
// every call fails (each copy keeps its data in memory only); once up, what
// one copy saved for a page another reads, and only for that page.
func TestPageSnapsDBKeepsEachPage(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	at := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	none := pageSnapsDB{func() *store.DB { return nil }}
	if err := none.SavePageSnap(ctx, "acme/app", "today", []byte("cards"), at); !errors.Is(err, errNoDB) {
		t.Fatalf("save with no database: %v, want errNoDB", err)
	}
	if _, _, _, err := none.PageSnap(ctx, "acme/app", "today"); !errors.Is(err, errNoDB) {
		t.Fatalf("read with no database: %v, want errNoDB", err)
	}
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	db, err := store.Open(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	d := pageSnapsDB{func() *store.DB { return db }}
	if err := d.SavePageSnap(ctx, "acme/app", "today", []byte("cards"), at); err != nil {
		t.Fatal(err)
	}
	if data, readAt, found, err := d.PageSnap(ctx, "Acme/App", "today"); err != nil || !found || string(data) != "cards" || !readAt.Equal(at) {
		t.Fatalf("read %q at %s %v %v", data, readAt, found, err)
	}
	if _, _, found, err := d.PageSnap(ctx, "acme/app", "home"); err != nil || found {
		t.Fatalf("Home read Today's data: %v %v", found, err)
	}
}

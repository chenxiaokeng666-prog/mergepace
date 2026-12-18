package main

import (
	"context"
	"errors"
	"fmt"
	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/integration"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/route"
	"github.com/mergepace/mergepace/internal/stats"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
	"github.com/mergepace/mergepace/internal/web"
)

// #905: closed docs tasks survive a restart however many review hand-outs
// came after them (task_closed has its own cap in the read), including
// one closed more than a day ago but within events.KeepClosedFor.
func TestClosedTasksSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, _, app1 := newPersister(t, url)
	p1.load(ctx)
	now := time.Now().UTC().Truncate(time.Second)
	app1.Events.Add(events.Event{At: now.Add(-24*time.Hour - 30*time.Minute), Repo: "acme/app", Kind: events.TaskClosed, Task: "mergepace:docs-1", Detail: "no_docs_needed: x"})
	app1.Events.Add(events.Event{At: now.Add(-23 * time.Hour), Repo: "acme/app", Kind: events.TaskClosed, Task: "mergepace:docs-2", Detail: "no_docs_needed: y"})
	for i := range keptLongerPerRepo + 10 {
		app1.Events.Add(events.Event{At: now.Add(-22*time.Hour + time.Duration(i)*time.Second), Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 100 + i, Agent: "octo/rev", Detail: "abc1234567890 -"})
	}
	p1.save(ctx)

	p2, _, app2 := newPersister(t, url)
	p2.load(ctx)
	closed := map[string]bool{}
	for _, e := range app2.Events.KeptLonger("acme/app") {
		if e.Kind == events.TaskClosed {
			closed[e.Task] = true
		}
	}
	if !closed["mergepace:docs-1"] || !closed["mergepace:docs-2"] {
		t.Fatalf("after a restart: closed tasks kept %v, want docs-1 and docs-2", closed)
	}
}

// #2650: the wired server saves "Allow" on a held task through
// AllowTask, and the router reads it back; before the database is up the
// save fails, so nothing is allowed.
func TestAllowTaskWiredToTheDatabase(t *testing.T) {
	t.Parallel()

	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	leases, _ := lease.Open("")
	app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
	useDatabase(app, &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now})
	if app.AllowTask == nil {
		t.Fatal("AllowTask isn't wired")
	}
	if err := app.AllowTask(context.Background(), "acme/app", "#12", "k", "octo", time.Now()); !errors.Is(err, errNoDB) {
		t.Fatalf("before the database is up: %v, want errNoDB", err)
	}
}

// With a database, an allow saved through the wired server is what the
// router reads, after a restart too.
func TestAllowTaskSurvivesRestart(t *testing.T) {
	url := freshDB(t)
	p, _, app := newPersister(t, url)
	useDatabase(app, p)
	p.conn.Store(p.db)
	ctx := context.Background()
	key := route.PathsKey([]string{".github/workflows/ci.yml"})
	if err := app.AllowTask(ctx, "acme/app", "#12", key, "octo", time.Now()); err != nil {
		t.Fatal(err)
	}
	p2, _, _ := newPersister(t, url)
	p2.conn.Store(p2.db)
	got, err := p2.taskAllows(ctx, "acme/app", []string{"#12", "#13"})
	if err != nil || len(got) != 1 || got["#12"] != key {
		t.Fatalf("after a restart: %v %v, want #12 allowed for its Paths line", got, err)
	}
}

// The server's usage store reads daily usage and usage reports (#2840):
// the web package finds them by type assertion, so a missing method hides
// usage everywhere without any error.
func TestUsageStoreReadsUsage(t *testing.T) {
	t.Parallel()
	var app web.Server
	app.Usage = usageDB{&persister{}}
	if _, ok := app.Usage.(web.OrgUsageReader); !ok {
		t.Error("Usage does not implement web.OrgUsageReader: All repositories shows no usage")
	}
	if _, ok := app.Usage.(interface {
		UsageReports(ctx context.Context, repo string, from, to time.Time) ([]store.UsageReport, error)
	}); !ok {
		t.Error("Usage does not implement the team report's usage reader")
	}
	if _, ok := app.Usage.(interface {
		StatsEventsBetween(ctx context.Context, repo string, from, to time.Time, prs []int, tasks []string) ([]stats.Event, error)
	}); !ok {
		t.Error("Usage does not implement the team report's event reader: the Team report reads no events")
	}
	// Without a database they answer web.ErrNoDatabase rather than panic.
	u := usageDB{&persister{}}
	// The Report's "What Mergepace prevented" counts events through it.
	if _, ok := any(app.Usage).(web.PreventedCounter); !ok {
		t.Error("Usage does not implement the Report's prevented counter: What Mergepace prevented never shows")
	}
	if _, err := u.PreventedCounts(context.Background(), "a/b", time.Now().Add(-time.Hour), time.Now()); !errors.Is(err, web.ErrNoDatabase) {
		t.Errorf("PreventedCounts without a database = %v, want web.ErrNoDatabase", err)
	}
	if _, err := u.StatsEventsBetween(context.Background(), "a/b", time.Now().Add(-time.Hour), time.Now(), nil, nil); !errors.Is(err, web.ErrNoDatabase) {
		t.Errorf("StatsEventsBetween without a database = %v, want web.ErrNoDatabase", err)
	}
	if _, err := u.UsageDays(context.Background(), nil, time.Time{}, time.Time{}); !errors.Is(err, web.ErrNoDatabase) {
		t.Errorf("UsageDays without a database = %v, want web.ErrNoDatabase", err)
	}
	if _, err := u.UsageReports(context.Background(), "a/b", time.Time{}, time.Time{}); !errors.Is(err, web.ErrNoDatabase) {
		t.Errorf("UsageReports without a database = %v, want web.ErrNoDatabase", err)
	}
}

// #3138: GitHub call counts go through the database: two server copies
// and a restart add up for the hour, a repeated save doesn't count twice,
// and before the database is up a save fails (kept for next time).
func TestGitHubCallsDBAcrossCopies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	if err := (githubCallsDB{func() *store.DB { return nil }}).SaveCalls(ctx, "c", nil, time.Now()); err == nil {
		t.Fatal("no error before the database is up")
	}
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	p, _, _ := newPersister(t, url)
	gs := githubCallsDB{func() *store.DB { return p.db }}
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":1,"full_name":"acme/app"}`))
	}))
	defer srv.Close()
	at := time.Date(2026, 11, 20, 12, 10, 0, 0, time.UTC)
	copyOf := func() (*github.Client, *github.CallCounts) {
		c := &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Now: func() time.Time { return at },
			Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
			RepoToken: func(context.Context, string, string) (string, error) { return "t", nil }}
		return c, c.KeepCalls(gs, "")
	}
	call := func(c *github.Client, caller string, n int) {
		t.Helper()
		for i := 0; i < n; i++ {
			if _, err := c.GetRepo(integration.WithCaller(ctx, caller), "acme", "app"); err != nil {
				t.Fatal(err)
			}
		}
	}
	a, ka := copyOf()
	b, kb := copyOf()
	call(a, "merge check", 4)
	call(b, "merge check", 2)
	call(b, "page", 3)
	for _, k := range []*github.CallCounts{ka, kb, kb} {
		if err := k.Save(ctx); err != nil {
			t.Fatal(err)
		}
	}
	ka.Stop(ctx) // a restarts
	a2, _ := copyOf()
	call(a2, "dispatcher", 1)
	u, ok := a2.HourUse(ctx, "acme", "app")
	if !ok || !u.AllCopies || u.Calls["merge check"] != 6 || u.Calls["page"] != 3 || u.Calls["dispatcher"] != 1 {
		t.Fatalf("hour's sums: %+v", u)
	}
}

// #3162: GitHub's answers kept in the database: a new copy (a fresh client
// on the same database) asks a repeat read with If-None-Match from the
// stored ETag and serves GitHub's 304 from the stored body; another
// installation's read never gets it; before the database is up every call
// fails, and reads go on without it.
func TestGitHubCacheDBStartsCopiesWarm(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	none := githubCacheDB{func() *store.DB { return nil }}
	if _, _, _, err := none.StoredAnswer(ctx, "a", "b", "/c"); err == nil {
		t.Fatal("no error reading before the database is up")
	}
	if err := none.SaveAnswers(ctx, nil, nil, time.Now()); err == nil {
		t.Fatal("no error saving before the database is up")
	}
	var mu sync.Mutex
	var sent []string
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		etag := `"v1-` + r.URL.Path + `"`
		mu.Lock()
		sent = append(sent, r.Header.Get("If-None-Match"))
		mu.Unlock()
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		fmt.Fprintf(w, `{"id":7,"full_name":%q,"default_branch":"main"}`, strings.TrimPrefix(r.URL.Path, "/repos/"))
	}))
	t.Cleanup(srv.Close)
	last := func() string { mu.Lock(); defer mu.Unlock(); return sent[len(sent)-1] }
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	p, _, _ := newPersister(t, url)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	newCopy := func() (*github.Client, *github.StoredAnswers) {
		c := &github.Client{BaseURL: srv.URL, HTTP: githubtest.HTTP(srv), Log: quiet,
			RepoToken: func(_ context.Context, owner, _ string) (string, error) { return "tok-" + owner, nil }}
		return c, c.KeepAnswers(githubCacheDB{func() *store.DB { return p.db }})
	}

	first, k := newCopy()
	if _, err := first.GetRepo(ctx, "acme", "app"); err != nil {
		t.Fatal(err)
	}
	if err := k.Save(ctx); err != nil {
		t.Fatal(err)
	}
	second, _ := newCopy()
	r, err := second.GetRepo(ctx, "acme", "app")
	if err != nil || r.ID != 7 || r.FullName != "acme/app" {
		t.Fatalf("new copy's read: %+v %v", r, err)
	}
	if got := last(); got != `"v1-/repos/acme/app"` {
		t.Fatalf("new copy sent If-None-Match %q; want the stored ETag", got)
	}
	if u, _ := second.HourUse(ctx, "acme", "app"); u.FromCache != 1 {
		t.Fatalf("answers from the cache %d; want 1", u.FromCache)
	}
	if _, err := second.GetRepo(ctx, "other", "app"); err != nil || last() != "" {
		t.Fatalf("another installation's read: %v, If-None-Match %q", err, last())
	}
}

// #3378: the wired server keeps merge holds in the database; before the
// database is up a read fails (and holds) and so does a save. With it, a
// hold saved through one copy is read by another started later.
func TestMergeHoldsWiredToTheDatabase(t *testing.T) {
	t.Parallel()

	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	useDatabase(app, &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now})
	if app.MergeHolds == nil {
		t.Fatal("MergeHolds isn't wired")
	}
	ctx := context.Background()
	now := time.Now()
	if err := app.MergeHolds.NoteMergeHold(ctx, "acme/app", now, now.Add(-time.Hour)); !errors.Is(err, errNoDB) {
		t.Fatalf("save before the database is up: %v, want errNoDB", err)
	}
	if _, err := app.MergeHolds.MergeHold(ctx, "acme/app", now.Add(-time.Hour)); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
}

func TestMergeHoldsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	p, _, app := newPersister(t, url)
	useDatabase(app, p)
	p.conn.Store(p.db)
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)
	if err := app.MergeHolds.NoteMergeHold(ctx, "acme/app", now, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	p2, _, app2 := newPersister(t, url)
	useDatabase(app2, p2)
	p2.conn.Store(p2.db)
	if at, err := app2.MergeHolds.MergeHold(ctx, "acme/app", now.Add(-time.Hour)); err != nil || !at.Equal(now) {
		t.Fatalf("after a restart: %v %v, want %v", at, err, now)
	}
}

// #3696: the wired router keeps prerequisites read as closed in the
// database; before the database is up each call fails, so the router
// reads the git host as without it.
func TestClosedIssuesWiredToTheDatabase(t *testing.T) {
	t.Parallel()

	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	leases, _ := lease.Open("")
	app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
	useDatabase(app, &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now})
	if app.Router.Closed == nil {
		t.Fatal("Router.Closed isn't wired")
	}
	ctx := context.Background()
	if err := app.Router.Closed.SaveClosedIssue(ctx, "acme/app", 31, time.Now(), time.Minute, 10); !errors.Is(err, errNoDB) {
		t.Fatalf("save before the database is up: %v, want errNoDB", err)
	}
	if _, err := app.Router.Closed.ClosedIssues(ctx, "acme/app", time.Now().Add(-time.Minute), 10); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
	if err := app.Router.Closed.ForgetClosedIssue(ctx, "acme/app", 31); !errors.Is(err, errNoDB) {
		t.Fatalf("forget before the database is up: %v, want errNoDB", err)
	}
}

// With a database, a closed prerequisite saved through one wired router
// is read by another server copy's.
func TestClosedIssuesSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	wired := func() *route.Router {
		p, _, app := newPersister(t, url)
		leases, _ := lease.Open("")
		app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
		useDatabase(app, p)
		p.conn.Store(p.db)
		return app.Router
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	if err := wired().Closed.SaveClosedIssue(ctx, "acme/app", 31, at, 15*time.Minute, 1000); err != nil {
		t.Fatal(err)
	}
	got, err := wired().Closed.ClosedIssues(ctx, "acme/app", at.Add(-time.Minute), 1000)
	if err != nil || len(got) != 1 || !got[31].Equal(at) {
		t.Fatalf("after a restart: %v %v, want #31 read at %v", got, err, at)
	}
}

// #3697: the sweep's facts go through the database the persister holds;
// before it is up each call fails, so the sweep works from memory.
func TestSweepFactsDBBeforeTheDatabase(t *testing.T) {
	t.Parallel()

	d := sweepFactsDB{(&persister{}).conn.Load}
	ctx := context.Background()
	if _, _, err := d.SweepFacts(ctx, "acme/app", 10); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
	if err := d.SaveSweepFacts(ctx, store.SweepBatch{MostRepos: 1, MostPulls: 1}); !errors.Is(err, errNoDB) {
		t.Fatalf("save before the database is up: %v, want errNoDB", err)
	}
}

// With a database, facts saved through one server copy's persister are
// read by another's.
func TestSweepFactsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	wired := func() sweepFactsDB {
		p, _, _ := newPersister(t, url)
		p.conn.Store(p.db)
		return sweepFactsDB{p.conn.Load}
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Microsecond).UTC()
	if err := wired().SaveSweepFacts(ctx, store.SweepBatch{MostRepos: 10, MostPulls: 10, StopBefore: at.Add(-time.Hour),
		Saves: []store.SweepSave{{Repo: "acme/app", Active: at, Listed: at, Busy: true, Pulls: []store.SweepPull{{Number: 7, Head: "s7", CheckedAt: at}}}}}); err != nil {
		t.Fatal(err)
	}
	r, pulls, err := wired().SweepFacts(ctx, "acme/app", 10)
	if err != nil || !r.Found || !r.Listed.Equal(at) || len(pulls) != 1 || pulls[0].Head != "s7" || !pulls[0].CheckedAt.Equal(at) {
		t.Fatalf("after a restart: %+v %v %v", r, pulls, err)
	}
}

// #3698: the wired router keeps its snapshot parts in the database; before
// the database is up each call fails, so the router reads the git host as
// without it.
func TestSnapshotsWiredToTheDatabase(t *testing.T) {
	t.Parallel()

	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	leases, _ := lease.Open("")
	app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
	useDatabase(app, &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now})
	if app.Router.Saved == nil {
		t.Fatal("Router.Saved isn't wired")
	}
	ctx := context.Background()
	part := store.SnapshotPart{Repo: "acme/app", Part: "queue", ReadAt: time.Now(), Data: []byte(`{"v":1}`)}
	if err := app.Router.Saved.WriteSnapshotParts(ctx, []store.SnapshotPart{part}, time.Hour, 10); !errors.Is(err, errNoDB) {
		t.Fatalf("write before the database is up: %v, want errNoDB", err)
	}
	if _, err := app.Router.Saved.SnapshotParts(ctx, "acme/app", time.Now().Add(-time.Minute)); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
}

// With a database, snapshot parts saved through one wired router are read
// by another server copy's, and go when the app is removed from the
// repository.
func TestSnapshotsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	wired := func() (*route.Router, launcherDB) {
		p, _, app := newPersister(t, url)
		leases, _ := lease.Open("")
		app.Router = &route.Router{Src: &github.Client{}, Leases: leases, Config: config.Default(), Now: time.Now}
		useDatabase(app, p)
		p.conn.Store(p.db)
		return app.Router, launcherDB{p}
	}
	at := time.Now().Add(-time.Minute).Truncate(time.Microsecond).UTC()
	first, _ := wired()
	if err := first.Saved.WriteSnapshotParts(ctx, []store.SnapshotPart{
		{Repo: "Acme/App", Part: "queue", ReadAt: at, Data: []byte(`{"v":1,"queue":2}`)},
		{Repo: "acme/other", Part: "queue", ReadAt: at, Data: []byte(`{"v":1,"queue":3}`)},
	}, time.Hour, 100); err != nil {
		t.Fatal(err)
	}
	second, st := wired()
	got, err := second.Saved.SnapshotParts(ctx, "acme/app", at.Add(-time.Second))
	if err != nil || len(got) != 1 || got[0].Part != "queue" || !got[0].ReadAt.Equal(at) || string(got[0].Data) != `{"v":1,"queue":2}` {
		t.Fatalf("after a restart: %+v %v", got, err)
	}
	if err := st.DropRepos(ctx, []string{"acme/other"}); err != nil {
		t.Fatal(err)
	}
	if got, err := second.Saved.SnapshotParts(ctx, "acme/other", at.Add(-time.Second)); err != nil || len(got) != 0 {
		t.Fatalf("after the app was removed: %+v %v", got, err)
	}
	if got, err := second.Saved.SnapshotParts(ctx, "acme/app", at.Add(-time.Second)); err != nil || len(got) != 1 {
		t.Fatalf("another repository's parts after the removal: %+v %v", got, err)
	}
}

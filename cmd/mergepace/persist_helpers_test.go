package main

import (
	"context"
	"io"
	"log/slog"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
	"github.com/mergepace/mergepace/internal/web"
)

// freshDB is a new migrated database, a copy of the shared template (see
// internal/testdb), so a test doesn't run every migration itself.
func freshDB(t *testing.T) string {
	t.Helper()
	return testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
}

func newPersister(t *testing.T, url string) (*persister, *lease.Store, *web.Server) {
	t.Helper()
	db, err := store.Open(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	leases, _ := lease.Open("")
	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	return &persister{db: db, leases: leases, prefs: &settings.Store{Base: config.Default()}, app: app,
		log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now}, leases, app
}

func sqlExec(t *testing.T, url, sql string) {
	t.Helper()
	c, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	if _, err := c.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}

func pending(l *events.Log) []events.Event { p, _ := l.Pending(); return p }

// eventually waits for ok, which turns true once a background read of the
// database (another copy's events, say) has ended: no timer, it yields to
// that read until then, and gives up only when the test's own deadline
// (go test -timeout) ends.
func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for !ok() {
		select {
		case <-t.Context().Done():
			t.Fatalf("%s: not before the test ended", what)
		default:
			runtime.Gosched()
		}
	}
}

// advisoryWaiting says whether some connection to the database at url waits
// for an advisory lock (a rename lock another copy holds).
func advisoryWaiting(t *testing.T, url string) bool {
	t.Helper()
	c, err := pgx.Connect(t.Context(), url)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close(context.Background())
	var waiting bool
	if err := c.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
		AND database = (SELECT oid FROM pg_database WHERE datname = current_database()))`).Scan(&waiting); err != nil {
		t.Fatal(err)
	}
	return waiting
}

// levelsDB opens a fresh migrated database for the levels copy, n times on
// the same database (one per server copy).
func levelsDB(t *testing.T, n int) []*store.DB {
	t.Helper()
	dbs, _ := levelsDBURL(t, n)
	return dbs
}

// levelsDBURL is levelsDB with the database's URL, for a test that writes a
// row as no store function would.
func levelsDBURL(t *testing.T, n int) ([]*store.DB, string) {
	t.Helper()
	url := testdb.Fresh(t, store.SchemaKey(), func(ctx context.Context, url string) error {
		db, err := store.Open(ctx, url)
		if err == nil {
			db.Close()
		}
		return err
	})
	var out []*store.DB
	for range n {
		db, err := store.Open(context.Background(), url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(db.Close)
		out = append(out, db)
	}
	return out, url
}

// fakeRepos is the code host for the copy: each repository's answer, and
// how often each was read.
type fakeRepos struct {
	mu    sync.Mutex
	repos map[string]github.Repo
	errs  map[string]error
	reads map[string]int
	// before, if set, is called before each read.
	before func(ctx context.Context, repo string) error
}

func (f *fakeRepos) get(ctx context.Context, owner, name string) (github.Repo, error) {
	full := owner + "/" + name
	if f.before != nil {
		if err := f.before(ctx, full); err != nil {
			return github.Repo{}, err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads == nil {
		f.reads = map[string]int{}
	}
	f.reads[full]++
	if err := f.errs[full]; err != nil {
		return github.Repo{}, err
	}
	r, ok := f.repos[full]
	if !ok {
		return github.Repo{}, &github.Error{Status: 404, Path: "/repos/" + full}
	}
	return r, nil
}

func (f *fakeRepos) readsOf(repo string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads[repo]
}

func ghRepo(id, ownerID int64, full, kind string) github.Repo {
	owner, _, _ := strings.Cut(full, "/")
	return github.Repo{ID: id, FullName: full, Owner: github.RepoOwner{Login: owner, ID: ownerID, Type: kind}}
}

func levelsBase() config.Config {
	base := config.Default()
	base.Merge.Reviewers = []string{"coderabbitai[bot]"}
	return base
}

// putRow saves st as a repository's repo_settings row.
func putRow(t *testing.T, db *store.DB, st settings.Settings) {
	t.Helper()
	st.UpdatedAt = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)
	if _, err := db.PutSettings(context.Background(), st, 0); err != nil {
		t.Fatal(err)
	}
}

func newLevelsCopy(db *store.DB, f *fakeRepos) levelsCopy {
	return levelsCopy{db: db, base: levelsBase(), host: "github.com", getRepo: f.get, version: "test",
		log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func splitTestEvents(n int) []events.Event {
	var es []events.Event
	for i := 1; i <= n; i++ {
		es = append(es, events.Event{Repo: "acme/app", Kind: events.PROpened, PR: i})
	}
	return es
}

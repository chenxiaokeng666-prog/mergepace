package ghapp

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/codehost/githubhost/githubtest"
)

// eventsGitHub serves GET /app with the app's events, counting reads;
// status, when set, is the answer instead.
type eventsGitHub struct {
	reads  atomic.Int32
	status atomic.Int32
	body   atomic.Value // string
}

func (g *eventsGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet || r.URL.Path != "/app" {
		http.NotFound(w, r)
		return
	}
	g.reads.Add(1)
	if s := g.status.Load(); s != 0 {
		http.Error(w, `{"message":"Forbidden"}`, int(s))
		return
	}
	fmt.Fprint(w, g.body.Load().(string))
}

func eventsApp(t *testing.T, body string) (*App, *eventsGitHub) {
	t.Helper()
	g := &eventsGitHub{}
	g.body.Store(body)
	srv := githubtest.NewServer(t, g)
	t.Cleanup(srv.Close)
	a := New(7, testKey, srv.URL)
	a.HTTP = githubtest.HTTP(srv)
	return a, g
}

const orgApp = `{"slug":"mergepace-test","owner":{"login":"acme","type":"Organization"},"events":["pull_request","merge_group","push","pull_request","Bad Name"]}`

// The events are GitHub's list, cleaned; the settings link is the
// owner's page for the app's permissions and events.
func TestReadEvents(t *testing.T) {
	t.Parallel()
	a, _ := eventsApp(t, orgApp)
	e, err := a.ReadEvents(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(e.Events, []string{"merge_group", "pull_request", "push"}) {
		t.Errorf("events %v", e.Events)
	}
	if !e.Has("merge_group") || e.Has("check_run") || e.Has("") {
		t.Errorf("Has: %+v", e)
	}
	if !strings.HasSuffix(e.Settings, "/organizations/acme/settings/apps/mergepace-test/permissions") || !strings.HasPrefix(e.Settings, "https://") {
		t.Errorf("settings %q", e.Settings)
	}

	u, _ := eventsApp(t, `{"slug":"mp","owner":{"login":"octo","type":"User"},"events":["push"]}`)
	if e, _ := u.ReadEvents(context.Background()); !strings.HasSuffix(e.Settings, "/settings/apps/mp/permissions") || strings.Contains(e.Settings, "organizations") {
		t.Errorf("user app settings %q", e.Settings)
	}
	bad, _ := eventsApp(t, `{"slug":"a/../b","owner":{"login":"x","type":"User"},"events":["push"]}`)
	if e, _ := bad.ReadEvents(context.Background()); e.Settings != "" {
		t.Errorf("unsafe slug linked: %q", e.Settings)
	}
}

// A refused read is an error, never an empty list.
func TestReadEventsRefused(t *testing.T) {
	t.Parallel()
	a, g := eventsApp(t, orgApp)
	g.status.Store(http.StatusForbidden)
	if e, err := a.ReadEvents(context.Background()); err == nil {
		t.Fatalf("no error: %+v", e)
	}
}

// memEvents is an EventsStore in memory, shared by "server copies".
type memEvents struct {
	mu   sync.Mutex
	rows map[int64]AppEvents
	fail error
}

func (m *memEvents) AppEvents(_ context.Context, id int64) (AppEvents, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return AppEvents{}, false, m.fail
	}
	e, ok := m.rows[id]
	return e, ok, nil
}
func (m *memEvents) SaveAppEvents(_ context.Context, id int64, e AppEvents) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.rows == nil {
		m.rows = map[int64]AppEvents{}
	}
	m.rows[id] = e
	return nil
}
func (m *memEvents) DropAppEvents(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.rows, id)
	return nil
}

// One read for the whole server: Ensure reads once, a restart and another
// copy read the saved answer, and only Refresh reads again.
func TestOwnEventsReadOnceSaved(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, g := eventsApp(t, orgApp)
	db := &memEvents{}
	o := &OwnEvents{App: a, Saved: db}
	if _, found := o.Known(ctx); found {
		t.Fatal("known before any read")
	}
	if g.reads.Load() != 0 {
		t.Fatal("Known read GitHub")
	}
	for i := 0; i < 3; i++ {
		if err := o.Ensure(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if n := g.reads.Load(); n != 1 {
		t.Fatalf("%d reads, want 1", n)
	}
	if e, found := o.Known(ctx); !found || !e.Has("merge_group") {
		t.Fatalf("known %+v %v", e, found)
	}
	// A restart, and another copy: the saved answer, no read.
	for _, again := range []*OwnEvents{{App: a, Saved: db}, {App: a, Saved: db}} {
		if err := again.Ensure(ctx); err != nil {
			t.Fatal(err)
		}
		if e, found := again.Known(ctx); !found || !e.Has("merge_group") {
			t.Fatalf("copy: %+v %v", e, found)
		}
	}
	if n := g.reads.Load(); n != 1 {
		t.Fatalf("%d reads after a restart, want 1", n)
	}
	// The install changed: one new read, and every copy sees it.
	g.body.Store(`{"slug":"mergepace-test","owner":{"login":"acme","type":"Organization"},"events":["push"]}`)
	if err := o.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if n := g.reads.Load(); n != 2 {
		t.Fatalf("%d reads after Refresh, want 2", n)
	}
	other := &OwnEvents{App: a, Saved: db}
	if e, found := other.Known(ctx); !found || e.Has("merge_group") {
		t.Fatalf("another copy after the change: %+v %v", e, found)
	}
}

// A refused read leaves nothing known, drops an older answer (it may be
// out of date), and isn't tried again by Ensure for ten minutes.
func TestOwnEventsRefusedFailsClosed(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, g := eventsApp(t, orgApp)
	now := time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	a.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	db := &memEvents{}
	o := &OwnEvents{App: a, Saved: db}
	if err := o.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	g.status.Store(http.StatusForbidden)
	if err := o.Refresh(ctx); err == nil {
		t.Fatal("a refused read gave no error")
	}
	if e, found := o.Known(ctx); found {
		t.Fatalf("known after a refused read: %+v", e)
	}
	reads := g.reads.Load()
	_ = o.Ensure(ctx)
	if g.reads.Load() != reads {
		t.Fatal("Ensure read again right after a failure")
	}
	g.status.Store(0)
	mu.Lock()
	now = now.Add(eventsRetry)
	mu.Unlock()
	if err := o.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if g.reads.Load() != reads+1 {
		t.Fatalf("reads %d, want %d", g.reads.Load(), reads+1)
	}
	if _, found := o.Known(ctx); !found {
		t.Fatal("not known after a good read")
	}
}

// ctxEvents is memEvents whose drop, as a database's would, fails once
// its context has run out.
type ctxEvents struct{ *memEvents }

func (c ctxEvents) DropAppEvents(ctx context.Context, id int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.memEvents.DropAppEvents(ctx, id)
}

// #4945: a read that fails because its context ran out still drops the
// saved answer, so it reads as not known (fail closed), not as the old
// answer.
func TestOwnEventsExpiredReadDrops(t *testing.T) {
	t.Parallel()
	a, g := eventsApp(t, orgApp)
	db := ctxEvents{&memEvents{}}
	o := &OwnEvents{App: a, Saved: db}
	if err := o.Ensure(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, found := o.Known(context.Background()); !found {
		t.Fatal("not known after a good read")
	}
	expired, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	if err := o.Refresh(expired); err == nil {
		t.Fatal("a read on an expired context gave no error")
	}
	if e, found := o.Known(context.Background()); found {
		t.Fatalf("the old answer stayed saved after the read ran out of time: %+v", e)
	}
	if other := (&OwnEvents{App: a, Saved: db}); other.Ensure(context.Background()) != nil || g.reads.Load() != 2 {
		t.Fatalf("another copy didn't read again: %d reads", g.reads.Load())
	}
}

// When the database can't say whether an answer is saved, Ensure reads
// nothing; Known falls back to this copy's memory.
func TestOwnEventsDatabaseDown(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	a, g := eventsApp(t, orgApp)
	db := &memEvents{fail: errors.New("down")}
	o := &OwnEvents{App: a, Saved: db}
	if err := o.Ensure(ctx); err == nil || g.reads.Load() != 0 {
		t.Fatalf("err %v, reads %d", err, g.reads.Load())
	}
	if _, found := o.Known(ctx); found {
		t.Fatal("known with nothing read")
	}
	// Memory only, without a database.
	m := &OwnEvents{App: a}
	if err := m.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if err := m.Ensure(ctx); err != nil {
		t.Fatal(err)
	}
	if e, found := m.Known(ctx); !found || !e.Has("merge_group") || g.reads.Load() != 1 {
		t.Fatalf("memory only: %+v %v, %d reads", e, found, g.reads.Load())
	}
}

// Refresh asked during a read reads once more after it, not once each.
func TestOwnEventsRefreshCoalesces(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	release := make(chan struct{})
	started := make(chan struct{}, 10)
	var reads atomic.Int32
	srv := githubtest.NewServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) == 1 {
			started <- struct{}{}
			<-release
		}
		fmt.Fprint(w, orgApp)
	}))
	t.Cleanup(srv.Close)
	a := New(7, testKey, srv.URL)
	a.HTTP = githubtest.HTTP(srv)
	o := &OwnEvents{App: a}
	done := make(chan error, 1)
	go func() { done <- o.Refresh(ctx) }()
	<-started
	for i := 0; i < 5; i++ {
		if err := o.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if n := reads.Load(); n != 2 {
		t.Fatalf("%d reads, want 2", n)
	}
}

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/agenttoken"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/integration/secret"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/testdb"
	"github.com/mergepace/mergepace/internal/web"
)

// Access keys: one cancelled before a restart stays cancelled after it,
// also when the database is read late (the server already answering); a
// token can't be made before that read (#1571), and one made after it is
// saved.
func TestAgentTokensLoadLateThenSave(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	signer, err := agenttoken.NewSigner("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	p1, _, app1 := newPersister(t, url)
	p1.load(ctx)
	keep, kc, _ := signer.Make("acme/app", "octo", now)
	gone, gc, _ := signer.Make("acme/app", "octo", now)
	app1.Issued.Add(kc, now)
	app1.Issued.Add(gc, now)
	if _, err := app1.Issued.Cancel(gc.Nonce, "octo", now); err != nil {
		t.Fatal(err)
	}
	p1.save(ctx)
	if list, _ := app1.Issued.Unsaved(now); len(list) != 0 {
		t.Fatalf("%d tokens not written", len(list))
	}

	// The restarted server answers before it has read the database.
	p2, _, app2 := newPersister(t, url)
	app2.Issued.WaitForSaved()
	p2.serving = now
	if _, err := app2.Issued.Check(signer, keep, now); !errors.Is(err, agenttoken.ErrNotRead) {
		t.Fatalf("before the late read: %v, want ErrNotRead", err)
	}
	_, nc, _ := signer.Make("acme/app", "octo", now)
	if err := app2.Issued.Add(nc, now); !errors.Is(err, agenttoken.ErrNotRead) {
		t.Fatalf("token made before the late read: %v, want ErrNotRead", err)
	}
	p2.save(ctx) // reads late, then saves
	if err := app2.Issued.Add(nc, now); err != nil {
		t.Fatalf("token made after the late read: %v", err)
	}
	if _, err := app2.Issued.Check(signer, gone, now); !errors.Is(err, agenttoken.ErrCancelled) {
		t.Fatalf("cancelled token after the late read: %v", err)
	}
	if _, err := app2.Issued.Check(signer, keep, now); err != nil {
		t.Fatalf("other token after the late read: %v", err)
	}
	// A cancel after the late read is saved too.
	if _, err := app2.Issued.Cancel(nc.Nonce, "octo", now); err != nil {
		t.Fatal(err)
	}
	p2.save(ctx)

	p3, _, app3 := newPersister(t, url)
	p3.load(ctx)
	for nonce, cancelled := range map[string]bool{kc.Nonce: false, gc.Nonce: true, nc.Nonce: true} {
		got, ok := app3.Issued.Get(nonce)
		if !ok || got.Cancelled.IsZero() == cancelled {
			t.Errorf("token %s after two restarts: %+v (found %v), want cancelled=%v", nonce, got, ok, cancelled)
		}
	}
}

// #274: a key's name, short ID and last-used time survive a restart, and
// "cancel every key here" on one copy is refused on another at once, after
// a restart too, while another repository's key keeps working.
func TestKeyNamesAndCancelAllSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	signer, err := agenttoken.NewSigner("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	pa, _, appA := newPersister(t, url)
	pb, _, appB := newPersister(t, url)
	for _, p := range []*persister{pa, pb} {
		p.app.Issued.WaitForSaved()
		p.load(ctx)
	}
	tok, c, _ := signer.Make("acme/app", "octo", now)
	other, oc, _ := signer.Make("acme/other", "octo", now)
	if err := appA.Issued.AddNamed(c, "laptop-1", now); err != nil {
		t.Fatal(err)
	}
	if err := appA.Issued.Add(oc, now); err != nil {
		t.Fatal(err)
	}
	used := now.Add(time.Minute)
	if _, err := appB.Issued.Check(signer, tok, used); err != nil {
		t.Fatal(err)
	}

	p2, _, app2 := newPersister(t, url)
	p2.load(ctx)
	got, ok := app2.Issued.Get(c.Nonce)
	if !ok || got.Name != "laptop-1" || got.Shown != c.Nonce[:agenttoken.ShownLen] || !got.LastUsed.Equal(used) {
		t.Fatalf("after a restart: %+v (found %v)", got, ok)
	}

	if n, err := appA.Issued.CancelRepoBy("acme/app", "admin", 7, now.Add(2*time.Minute)); err != nil || n != 1 {
		t.Fatalf("CancelRepo = %d, %v; want 1", n, err)
	}
	for _, app := range []*web.Server{appB, app2} {
		if _, err := app.Issued.Check(signer, tok, now.Add(3*time.Minute)); !errors.Is(err, agenttoken.ErrCancelled) {
			t.Fatalf("cancelled on another copy: %v, want ErrCancelled", err)
		}
		if _, err := app.Issued.Check(signer, other, now.Add(3*time.Minute)); err != nil {
			t.Fatalf("another repository's key: %v", err)
		}
	}
	p3, _, app3 := newPersister(t, url)
	p3.load(ctx)
	if got, _ := app3.Issued.Get(c.Nonce); got.Cancelled.IsZero() || got.CancelledBy != "admin" || got.Name != "laptop-1" {
		t.Fatalf("after another restart: %+v", got)
	}
}

// #917: two server copies on one database share access keys at once, with
// no save in between: a key made on A works on B, and once cancelled on A
// it is refused on B at the next call. The start key cap counts both
// copies' keys.
func TestCopiesShareKeys(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	signer, err := agenttoken.NewSigner("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	pa, _, appA := newPersister(t, url)
	pb, _, appB := newPersister(t, url)
	for _, p := range []*persister{pa, pb} {
		p.app.Issued.WaitForSaved()
		p.load(ctx)
	}
	tok, c, _ := signer.Make("acme/app", "octo", now)
	if err := appA.Issued.Add(c, now); err != nil {
		t.Fatal(err)
	}
	if _, err := appB.Issued.Check(signer, tok, now); err != nil {
		t.Fatalf("copy B, key made on A: %v", err)
	}
	if _, err := appA.Issued.Cancel(c.Nonce, "octo", now); err != nil {
		t.Fatal(err)
	}
	if _, err := appB.Issued.Check(signer, tok, now); !errors.Is(err, agenttoken.ErrCancelled) {
		t.Fatalf("copy B after A cancelled: %v, want ErrCancelled", err)
	}

	_, w, _ := signer.MakeWorker([]string{"acme/app"}, agenttoken.RoleBuilder, "octo", 7, now)
	if err := appA.Issued.Add(w, now); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < agenttoken.MaxLiveStarts; i++ {
		_, sc, _ := signer.MakeStart(w, "acme/app", fmt.Sprintf("s-%d", i), now)
		on := appA
		if i%2 == 1 {
			on = appB
		}
		if err := on.Issued.Add(sc, now); err != nil {
			t.Fatalf("start %d: %v", i, err)
		}
	}
	_, sc, _ := signer.MakeStart(w, "acme/app", "s-over", now)
	if err := appB.Issued.Add(sc, now); !errors.Is(err, agenttoken.ErrTooManyStarts) {
		t.Fatalf("one start key past the cap, across copies: %v", err)
	}
}

// #154: the wired server keeps agent checks in the database; before the
// database is up a report fails and a read counts as unread.
func TestAgentChecksWiredToTheDatabase(t *testing.T) {
	t.Parallel()

	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	useDatabase(app, &persister{log: slog.New(slog.NewTextHandler(io.Discard, nil)), now: time.Now})
	if app.AgentChecks == nil {
		t.Fatal("AgentChecks isn't wired")
	}
	ctx := context.Background()
	if err := app.AgentChecks.ReportAgentChecks(ctx, "acme/app", 1, "aaa", "octo/b", []store.AgentCheck{{Name: "tests", Passed: true}}, time.Now()); !errors.Is(err, errNoDB) {
		t.Fatalf("report before the database is up: %v, want errNoDB", err)
	}
	if _, err := app.AgentChecks.AgentChecks(ctx, "acme/app", 1, "aaa"); !errors.Is(err, errNoDB) {
		t.Fatalf("read before the database is up: %v, want errNoDB", err)
	}
	// "Mark as not run here" (#6308) reaches the database through the
	// same store, and changes nothing before it is up.
	m, ok := app.AgentChecks.(notRunMarker)
	if !ok {
		t.Fatal("the agent checks store can't mark a check not run here")
	}
	if err := m.MarkAgentCheckNotRun(ctx, "acme/app", 1, "aaa", "tests", "octo", "no Docker", time.Now()); !errors.Is(err, errNoDB) {
		t.Fatalf("mark before the database is up: %v, want errNoDB", err)
	}
}

// notRunMarker is what web's "Mark as not run here" asks of the agent
// checks store (#6308).
type notRunMarker interface {
	MarkAgentCheckNotRun(ctx context.Context, repo string, pr int, head, name, by, reason string, at time.Time) error
}

// With a database, checks reported through the wired server are read back
// by another server copy, after a restart too.
func TestAgentChecksSurviveRestart(t *testing.T) {
	url := freshDB(t)
	p, _, app := newPersister(t, url)
	useDatabase(app, p)
	p.conn.Store(p.db)
	ctx := context.Background()
	if err := app.AgentChecks.ReportAgentChecks(ctx, "acme/app", 1, "aaa", "octo/b", []store.AgentCheck{{Name: "tests", Passed: true}, {Name: "e2e"}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	// A person's "not run here" mark (#6308) is saved with the check.
	if err := app.AgentChecks.(notRunMarker).MarkAgentCheckNotRun(ctx, "acme/app", 1, "aaa", "e2e", "octo", "no Docker", time.Now()); err != nil {
		t.Fatal(err)
	}
	p2, _, app2 := newPersister(t, url)
	useDatabase(app2, p2)
	p2.conn.Store(p2.db)
	got, err := app2.AgentChecks.AgentChecks(ctx, "acme/app", 1, "aaa")
	if err != nil || len(got) != 2 || got[1].Name != "tests" || !got[1].Passed || got[1].Agent != "octo/b" {
		t.Fatalf("after a restart: %+v %v", got, err)
	}
	if e := got[0]; e.Name != "e2e" || !e.Skipped || e.NotRun == nil || e.NotRun.By != "octo" || e.NotRun.Reason != "no Docker" {
		t.Fatalf("the mark after a restart: %+v", e)
	}
}

// At start, launcher secrets a copy not updated yet saved the old way are
// moved onto the credential store; what can't be moved is logged by
// launcher ID only, and a failed move logs no secret either (#3590).
func TestMoveLauncherSecretsAtStart(t *testing.T) {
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
	sealer, err := secret.NewSealer("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatal(err)
	}
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	sealed := sealer.Seal("l-old", "s3cret-token-value")
	bad := append([]byte{9}, "s3cret-token-value"...)
	for id, b := range map[string][]byte{"l-old": sealed, "l-bad": bad} {
		if _, err := conn.Exec(ctx, `INSERT INTO launchers (id, repo, kind, role, url, secret, created) VALUES ($1, 'acme/app', 'webhook', 'builder', 'https://hooks.example.com/start', $2, now())`, id, b); err != nil {
			t.Fatal(err)
		}
	}
	noSecret := func(log string) {
		t.Helper()
		for _, s := range []string{"s3cret", fmt.Sprintf("%x", sealed), fmt.Sprintf("%x", bad), string(sealed)} {
			if strings.Contains(log, s) {
				t.Fatalf("the log has a secret: %s", log)
			}
		}
	}
	var logs bytes.Buffer
	moveLauncherSecrets(ctx, slog.New(slog.NewTextHandler(&logs, nil)), p.db.MoveLauncherSecrets)
	got := logs.String()
	noSecret(got)
	if !strings.Contains(got, "moved=1") || !strings.Contains(got, "launchers=l-bad") || strings.Contains(got, "l-old") {
		t.Fatalf("log = %s", got)
	}
	ls, err := p.db.RepoLaunchers(ctx, "acme/app")
	if err != nil || len(ls) != 2 {
		t.Fatalf("launchers: %d, %v", len(ls), err)
	}
	for _, l := range ls {
		if l.ID == "l-old" {
			if plain, err := sealer.Open(l.ID, l.Sealed); err != nil || plain != "s3cret-token-value" {
				t.Fatalf("l-old's secret after the move: %v", err)
			}
		} else if l.Sealed != nil {
			t.Fatal("l-bad's old value was read")
		}
	}

	// A move that fails (here, the database call is cancelled) says so,
	// without a secret.
	logs.Reset()
	done, cancel := context.WithCancel(ctx)
	cancel()
	moveLauncherSecrets(done, slog.New(slog.NewTextHandler(&logs, nil)), p.db.MoveLauncherSecrets)
	got = logs.String()
	noSecret(got)
	if !strings.Contains(got, "level=WARN") || !strings.Contains(got, "runs again at the next start") {
		t.Fatalf("log of a failed move = %s", got)
	}
	logs.Reset()
	moveLauncherSecrets(ctx, slog.New(slog.NewTextHandler(&logs, nil)), func(context.Context) (int, []string, error) {
		return 0, nil, errors.New("boom")
	})
	if got := logs.String(); !strings.Contains(got, "err=boom") {
		t.Fatalf("log of an error = %s", got)
	}
}

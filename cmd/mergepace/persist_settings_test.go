package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/approvals"
	"github.com/mergepace/mergepace/internal/config"
	"github.com/mergepace/mergepace/internal/events"
	"github.com/mergepace/mergepace/internal/github"
	"github.com/mergepace/mergepace/internal/lease"
	"github.com/mergepace/mergepace/internal/settings"
	"github.com/mergepace/mergepace/internal/store"
	"github.com/mergepace/mergepace/internal/web"
)

// A repository's settings survive a restart; a late read keeps edits made
// meanwhile and writes them.
func TestSettingsSurviveRestart(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Microsecond)
	p1, _, _ := newPersister(t, url)
	p1.load(ctx)
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: now}
	if err := p1.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	p1.save(ctx)

	p2, _, _ := newPersister(t, url)
	p2.load(ctx)
	if got, ok := p2.prefs.Get("acme/app"); !ok || got.ClaimMinutes != 45 {
		t.Fatalf("settings lost across a restart: %+v %v", got, ok)
	}
	if n := len(p2.prefs.Unwritten()); n != 0 {
		t.Fatalf("restored settings would be written straight back: %d", n)
	}

	// p3 serves before the database answers; someone edits meanwhile.
	p3, _, _ := newPersister(t, url)
	p3.serving = time.Now()
	st.MaxAgents, st.UpdatedAt = 5, now.Add(time.Minute)
	if err := p3.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	p3.save(ctx) // the late read, then the write
	p4, _, _ := newPersister(t, url)
	p4.load(ctx)
	if got, _ := p4.prefs.Get("acme/app"); got.MaxAgents != 5 {
		t.Fatalf("the newer edit was lost: %+v", got)
	}
}

// A settings change is written a few seconds later without waiting for the
// regular save.
func TestSettingsChangeSavesSoon(t *testing.T) {
	url := freshDB(t)
	p, _, _ := newPersister(t, url)
	p.load(context.Background())
	p.kicks = make(chan struct{}, 1)
	p.prefs.Changed = p.kick
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go p.run(ctx)
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: time.Now()}
	if err := p.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	// The row is there once the run wrote it: wait for that, not for a time.
	eventually(t, "the change was saved soon", func() bool {
		got, _, err := p.db.LoadSettings(context.Background())
		return err == nil && len(got) == 1
	})
}

// A failed first read of settings is retried; edits in between are refused
// by the page (ready is false) and the read then brings saved ones back.
func TestSettingsLoadRetried(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, _, _ := newPersister(t, url)
	p1.load(ctx)
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: time.Now()}
	p1.prefs.Set(st)
	p1.save(ctx)

	p2, _, _ := newPersister(t, url)
	sqlExec(t, url, "ALTER TABLE repo_settings RENAME TO repo_settings_away")
	p2.load(ctx)
	if p2.ready() {
		t.Fatal("ready although saved settings weren't read")
	}
	p2.save(ctx) // must not write anything yet
	sqlExec(t, url, "ALTER TABLE repo_settings_away RENAME TO repo_settings")
	p2.save(ctx)
	if !p2.ready() {
		t.Fatal("not ready after a successful retry")
	}
	if got, ok := p2.prefs.Get("acme/app"); !ok || got.ClaimMinutes != 45 {
		t.Fatalf("saved settings lost: %+v %v", got, ok)
	}
}

// One unreadable settings row doesn't stop claims from being saved.
func TestBadSettingsRowDoesNotStopSaving(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p1, leases1, _ := newPersister(t, url)
	sqlExec(t, url, `INSERT INTO repo_settings (repo, settings, updated_at) VALUES ('acme/bad', 'null', now())`)
	p1.load(ctx)
	if !p1.ready() {
		t.Fatal("a bad settings row blocked loading")
	}
	l, _ := leases1.Grant("acme/app", "octo/b1", "#1", nil, time.Hour, time.Now())
	p1.save(ctx)
	p2, leases2, _ := newPersister(t, url)
	p2.load(ctx)
	if _, ok := leases2.Get(l.ID, time.Now()); !ok {
		t.Fatal("the claim wasn't saved")
	}
}

// With DATABASE_URL set but the database not open, the start says the
// Setup checks (and the other one-copy jobs) don't run until it opens.
func TestStartSaysWhatWaitsForTheDatabase(t *testing.T) {
	var logs bytes.Buffer
	leases, _ := lease.Open("")
	app, _ := web.New(&github.Client{}, config.Default(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := &persister{url: "postgres://mergepace@127.0.0.1:1/none?connect_timeout=1&sslmode=disable", leases: leases,
		prefs: &settings.Store{Base: config.Default()}, app: app, log: slog.New(slog.NewTextHandler(&logs, nil)), now: time.Now}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	p.start(ctx)
	if p.ready() || !strings.Contains(logs.String(), "the Setup checks don't run") {
		t.Fatalf("ready %v, logs:\n%s", p.ready(), logs.String())
	}
	// The access keys log with the server's logger (a cancel they can't
	// queue, persist.go's start), not a logger of their own.
	if app.Issued.Log != p.log {
		t.Fatalf("Issued.Log = %p, want the server's logger %p", app.Issued.Log, p.log)
	}
	app.Issued.Log.Warn("from the access keys")
	if !strings.Contains(logs.String(), "from the access keys") {
		t.Errorf("the access keys' log line isn't in the server's log:\n%s", logs.String())
	}
}

// #919: two server copies on one database. An approval recorded on A
// counts on B at once; an event recorded on A is read on B once A wrote it
// (within flushEvery); a settings change on A is used on B at B's next
// check (within 10 seconds); a change on B made on an older copy of the
// settings never undoes A's pause.
func TestCopiesShareApprovalsEventsSettings(t *testing.T) {
	// Written within flushEvery (saveSoon, or the tick), read at the first
	// tick at least settingsCheckEvery after the last check.
	if worst := 2*flushEvery + settingsCheckEvery; worst > 10*time.Second || saveSoon > flushEvery {
		t.Fatalf("a settings change could take %v to reach another copy, want at most 10s", worst)
	}
	url := freshDB(t)
	ctx := context.Background()
	pa, _, appA := newPersister(t, url)
	pb, _, appB := newPersister(t, url)
	for _, p := range []*persister{pa, pb} {
		p.conn.Store(p.db) // connected, as connectLocked leaves it
		p.load(ctx)
	}

	// Approvals: written before Record answers, counted on B at once.
	a := approvals.Approval{Repo: "acme/app", PR: 7, SHA: "abc", Agent: "octo/reviewer", At: time.Now(), TokenNonce: "k1"}
	if _, clash, err := appA.Approvals.Record(ctx, a); err != nil || clash {
		t.Fatal(clash, err)
	}
	if got, err := appB.Approvals.Lookup(ctx, "acme/app", 7, "abc"); err != nil || len(got) != 1 || got[0].TokenNonce != "k1" {
		t.Fatalf("copy B, approval made on A: %+v %v", got, err)
	}
	a.TokenNonce = "k2" // the same name through another key, on B
	if _, clash, err := appB.Approvals.Record(ctx, a); err != nil || !clash {
		t.Fatalf("copy B, same name through another key: clash %v, %v", clash, err)
	}

	// Events: a hand-out on A counts on B once A wrote it.
	appA.Events.Add(events.Event{Repo: "acme/app", Kind: events.ReviewHandedOut, PR: 7, Detail: "abc -"})
	pa.flush(ctx)
	// B reads the database in the background (never under its locks), so
	// it counts the hand-out within one read.
	eventually(t, "copy B counts the hand-out recorded on A", func() bool {
		kl := appB.Events.KeptLonger("acme/app")
		return len(kl) == 1 && kl[0].PR == 7
	})
	eventually(t, "copy B's recent events", func() bool { return len(appB.Events.Recent("acme/app", 10)) == 1 })

	// Settings: A saves; B uses them at its next check.
	now := time.Now().UTC().Truncate(time.Microsecond)
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: now}
	if err := pa.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx)
	pb.flush(ctx) // checked just now: not read yet
	pb.settingsChecked = time.Time{}
	pb.flush(ctx)
	if got, ok := pb.prefs.Get("acme/app"); !ok || got.ClaimMinutes != 45 {
		t.Fatalf("copy B after its check: %+v %v", got, ok)
	}

	// A pauses; B, not checked since, edits: the edit is made on the
	// saved row (Fresh), so the pause stays.
	if _, _, err := pa.prefs.Update("acme/app", func(s *settings.Settings) {
		s.Paused = &settings.Pause{By: "octo", Since: now}
		s.UpdatedAt = now.Add(time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx)
	st.MaxAgents, st.UpdatedAt = 4, now.Add(2*time.Second)
	if err := pb.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	pb.flush(ctx)
	pa.settingsChecked = time.Time{}
	pa.flush(ctx)
	for name, p := range map[string]*persister{"A": pa, "B": pb} {
		got, _ := p.prefs.Get("acme/app")
		if got.Paused == nil || got.MaxAgents != 4 {
			t.Fatalf("copy %s: pause %v, max agents %d; want the pause kept and 4", name, got.Paused, got.MaxAgents)
		}
	}

	// A change made on an older copy (no fresh read) is refused, then
	// merged onto the newer saved row: A's resume and B's edit both stay.
	pb.prefs.Fresh = nil
	if _, _, err := pa.prefs.Update("acme/app", func(s *settings.Settings) { s.Paused, s.UpdatedAt = nil, now.Add(3*time.Second) }); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx)
	if _, _, err := pb.prefs.Update("acme/app", func(s *settings.Settings) { s.MaxAgents, s.UpdatedAt = 6, now.Add(4*time.Second) }); err != nil {
		t.Fatal(err)
	}
	pb.flush(ctx) // refused, merged
	pb.flush(ctx) // written on the newer row
	if got, _ := pb.prefs.Get("acme/app"); got.Paused != nil || got.MaxAgents != 6 || len(pb.prefs.Unwritten()) != 0 {
		t.Fatalf("copy B after its stale change was merged: %+v", got)
	}
	saved, ok, err := pb.db.SettingsRow(ctx, "acme/app")
	if err != nil || !ok || saved.Settings.MaxAgents != 6 || saved.Settings.Paused != nil {
		t.Fatalf("saved row: %+v %v %v", saved, ok, err)
	}
}

// #919 review: A edits while B pauses at the same moment (both read the
// same row first). A writes first, so B's write is refused: B's pause must
// still end up saved, with A's edit, on both copies. A pause made on a
// stale copy (no fresh read) after another copy's change is kept too.
func TestConcurrentPauseIsSaved(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	pa, _, _ := newPersister(t, url)
	pb, _, _ := newPersister(t, url)
	for _, p := range []*persister{pa, pb} {
		p.conn.Store(p.db)
		p.load(ctx)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: now}
	if err := pa.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx)
	pb.settingsChecked = time.Time{}
	pb.flush(ctx)

	// Both edit at once, each on the row as saved (Fresh ran first).
	if _, _, err := pa.prefs.Update("acme/app", func(s *settings.Settings) { s.MaxAgents, s.UpdatedAt = 5, now.Add(time.Second) }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pb.prefs.Update("acme/app", func(s *settings.Settings) {
		s.Paused, s.UpdatedAt = &settings.Pause{By: "octo", Since: now}, now.Add(time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx) // A saves first
	pb.flush(ctx) // B's write is refused: merged onto A's row
	pb.flush(ctx) // and written
	saved, ok, err := pa.db.SettingsRow(ctx, "acme/app")
	if err != nil || !ok || saved.Settings.Paused == nil || saved.Settings.MaxAgents != 5 {
		t.Fatalf("saved row: pause %v, max agents %d (%v %v); want the pause and 5", saved.Settings.Paused, saved.Settings.MaxAgents, ok, err)
	}
	pa.settingsChecked = time.Time{}
	pa.flush(ctx)
	for name, p := range map[string]*persister{"A": pa, "B": pb} {
		got, _ := p.prefs.Get("acme/app")
		if got.Paused == nil || got.MaxAgents != 5 {
			t.Fatalf("copy %s: pause %v, max agents %d; want the pause and 5", name, got.Paused, got.MaxAgents)
		}
	}

	// Review finding 2: B's first change is refused while B changed the
	// repository again (on a stale copy: no fresh read). The later change
	// must not be written over A's pause.
	pb.prefs.Fresh = nil
	if _, _, err := pa.prefs.Update("acme/app", func(s *settings.Settings) {
		s.Paused, s.UpdatedAt = nil, now.Add(2*time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx) // A resumed
	if _, _, err := pa.prefs.Update("acme/app", func(s *settings.Settings) {
		s.Paused, s.UpdatedAt = &settings.Pause{By: "octo/a", Since: now}, now.Add(3*time.Second)
	}); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx) // and paused again; B still holds the first pause
	if _, _, err := pb.prefs.Update("acme/app", func(s *settings.Settings) { s.ClaimMinutes, s.UpdatedAt = 50, now.Add(4*time.Second) }); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pb.prefs.Update("acme/app", func(s *settings.Settings) { s.MaxAgents, s.UpdatedAt = 6, now.Add(5*time.Second) }); err != nil {
		t.Fatal(err)
	}
	pb.flush(ctx)
	pb.flush(ctx)
	saved, _, _ = pa.db.SettingsRow(ctx, "acme/app")
	if p := saved.Settings.Paused; p == nil || p.By != "octo/a" || saved.Settings.ClaimMinutes != 50 || saved.Settings.MaxAgents != 6 {
		t.Fatalf("saved row: %+v; want A's pause with B's two edits", saved.Settings)
	}
	if n := len(pb.prefs.Unwritten()); n != 0 {
		t.Fatalf("%d changes left unwritten on B", n)
	}
}

// #919 review finding 2: another copy saves a row this copy can't read
// (e.g. a newer version's value). This copy keeps its pause at the next
// check, and its next edit never writes over the row.
func TestUnreadableSettingsRowFailsClosed(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	pa, _, _ := newPersister(t, url)
	pb, _, _ := newPersister(t, url)
	for _, p := range []*persister{pa, pb} {
		p.conn.Store(p.db)
		p.load(ctx)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: now}
	if err := pa.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	if _, _, err := pa.prefs.Update("acme/app", func(s *settings.Settings) { s.Paused = &settings.Pause{By: "octo", Since: now} }); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx)
	pb.settingsChecked = time.Time{}
	pb.flush(ctx)
	if got, _ := pb.prefs.Get("acme/app"); got.Paused == nil {
		t.Fatal("copy B didn't get the pause")
	}

	// Another copy saves a value B refuses; the row is still paused.
	row, _, err := pa.db.SettingsRow(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	odd := row.Settings
	odd.MaxAgents, odd.UpdatedAt = settings.MaxAgents+50, now.Add(time.Second)
	oddVer, err := pa.db.PutSettings(ctx, odd, row.Version)
	if err != nil {
		t.Fatal(err)
	}
	if r, ok, err := pb.db.SettingsRow(ctx, "acme/app"); err != nil || ok || !r.Unreadable {
		t.Fatalf("row read as %+v %v %v; want unreadable", r, ok, err)
	}

	pb.settingsChecked = time.Time{}
	pb.flush(ctx)
	if got, ok := pb.prefs.Get("acme/app"); !ok || got.Paused == nil {
		t.Fatalf("copy B after its check: %+v %v; want the pause kept", got, ok)
	}

	// B edits (Fresh reads the unreadable row first): nothing is written
	// over it, and the change waits.
	if _, _, err := pb.prefs.Update("acme/app", func(s *settings.Settings) { s.ClaimMinutes, s.UpdatedAt = 50, now.Add(2*time.Second) }); err != nil {
		t.Fatal(err)
	}
	if got, _ := pb.prefs.Get("acme/app"); got.Paused == nil {
		t.Fatal("copy B dropped the pause on its edit")
	}
	pb.flush(ctx)
	pb.flush(ctx)
	r, _, _ := pb.db.SettingsRow(ctx, "acme/app")
	if !r.Unreadable || r.Version != oddVer {
		t.Fatalf("saved row after B's edit: version %d (unreadable %v); want %d, untouched (still paused)", r.Version, r.Unreadable, oddVer)
	}
	if n := len(pb.prefs.Unwritten()); n != 1 {
		t.Fatalf("%d changes waiting on B, want 1", n)
	}
}

// #919 review (5423e44) finding 2: a pause confirmed on a copy that can't
// read the saved row still reaches the row, the stricter way, and every
// other key of the row is kept; the rest of the change waits.
func TestPauseOntoUnreadableRowIsSaved(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	pa, _, _ := newPersister(t, url)
	pb, _, _ := newPersister(t, url)
	for _, p := range []*persister{pa, pb} {
		p.conn.Store(p.db)
		p.load(ctx)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	st := settings.Settings{Repo: "acme/app", Label: "ready", MinAgents: 1, MaxAgents: 3, TargetMergeHours: 1, ClaimMinutes: 45, UpdatedAt: now}
	if err := pa.prefs.Set(st); err != nil {
		t.Fatal(err)
	}
	pa.flush(ctx)
	pb.settingsChecked = time.Time{}
	pb.flush(ctx)

	// Another copy saves a value B refuses; the row isn't paused.
	row, _, err := pa.db.SettingsRow(ctx, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	odd := row.Settings
	odd.MaxAgents, odd.UpdatedAt = settings.MaxAgents+50, now.Add(time.Second)
	if _, err := pa.db.PutSettings(ctx, odd, row.Version); err != nil {
		t.Fatal(err)
	}

	// B pauses and turns the mode stricter: the API answers OK.
	if _, _, err := pb.prefs.Update("acme/app", func(s *settings.Settings) {
		s.Paused = &settings.Pause{By: "octo/b", Since: now}
		s.Mode = settings.ModeHandOut
		s.ClaimMinutes = 50
	}); err != nil {
		t.Fatal(err)
	}
	pb.flush(ctx)
	r, _, _ := pb.db.SettingsRow(ctx, "acme/app")
	ver := r.Version
	pb.flush(ctx)
	pb.flush(ctx)
	if r, _, _ = pb.db.SettingsRow(ctx, "acme/app"); r.Version != ver || !r.Unreadable {
		t.Fatalf("row version %d (unreadable %v) after more flushes, want %d: the patch is written once", r.Version, r.Unreadable, ver)
	}

	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var paused, mode, maxAgents, claim string
	if err := conn.QueryRow(ctx, `SELECT coalesce(settings->'paused'->>'by',''), coalesce(settings->>'mode',''), settings->>'max_agents', settings->>'claim_minutes'
		FROM repo_settings WHERE repo = 'acme/app'`).Scan(&paused, &mode, &maxAgents, &claim); err != nil {
		t.Fatal(err)
	}
	if paused != "octo/b" || mode != settings.ModeHandOut {
		t.Fatalf("row: paused by %q, mode %q; want B's pause and mode saved", paused, mode)
	}
	if maxAgents != strconv.Itoa(settings.MaxAgents+50) || claim != "45" {
		t.Fatalf("row: max_agents %s, claim_minutes %s; want the other copy's kept and B's edit waiting", maxAgents, claim)
	}
	if n := len(pb.prefs.Unwritten()); n != 1 {
		t.Fatalf("%d changes waiting on B, want 1", n)
	}
}

// Old connection log rows are deleted by the hourly prune even when their
// organization adds none; a failing delete is retried at the next flush and
// doesn't stop the other prunes.
func TestFlushPrunesOldConnectionLog(t *testing.T) {
	url := freshDB(t)
	ctx := context.Background()
	p, _, _ := newPersister(t, url)
	clock := time.Now()
	p.now = func() time.Time { return clock }
	p.load(ctx)
	p.conn.Store(p.db)
	sqlExec(t, url, fmt.Sprintf(`INSERT INTO connection_log (org, connection_id, integration, at, caller, method, write, outcome)
		VALUES ('quiet', 'c-1', 'fake', '%s', 'page', 'GET', false, 'ok')`, clock.Add(-store.ConnectionLogKeep-time.Hour).UTC().Format(time.RFC3339)))
	sqlExec(t, url, `INSERT INTO connection_log_counts (org, n) VALUES ('quiet', 1)`)
	count := func() int {
		c, err := pgx.Connect(ctx, url)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close(ctx)
		var n int
		if err := c.QueryRow(ctx, `SELECT count(*) FROM connection_log`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	sqlExec(t, url, `ALTER TABLE connection_log_counts RENAME TO connection_log_counts_off`)
	p.flush(ctx)
	if !p.prunedConnLog.IsZero() || p.pruned.IsZero() || p.prunedDropped.IsZero() {
		t.Fatalf("after a failing delete: log %v, approvals %v, dropped %v", p.prunedConnLog, p.pruned, p.prunedDropped)
	}
	sqlExec(t, url, `ALTER TABLE connection_log_counts_off RENAME TO connection_log_counts`)
	p.flush(ctx)
	if n := count(); n != 0 {
		t.Fatalf("old rows after a flush: %d", n)
	}
	if p.prunedConnLog.IsZero() {
		t.Error("the prune time was not set")
	}
}

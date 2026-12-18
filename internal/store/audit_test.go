package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mergepace/mergepace/internal/events"
)

// addAuditRows writes events of repo, kind at each time, in that order.
func addAuditRows(t *testing.T, db *DB, repo, kind string, at ...time.Time) {
	t.Helper()
	for _, a := range at {
		if _, err := db.pool.Exec(context.Background(), `INSERT INTO events (at, repo, kind, agent, detail) VALUES ($1, $2, $3, 'octo', $4)`,
			a, repo, kind, kind+" "+a.Format(time.RFC3339Nano)); err != nil {
			t.Fatal(err)
		}
	}
}

// AuditEvents reads a repository's audit events newest first, for 400
// days, other kinds and repositories left out, names without case.
func TestAuditEvents(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	addAuditRows(t, db, "acme/app", events.SettingChanged, now.Add(-time.Hour))
	addAuditRows(t, db, "Acme/App", events.PRMerged, now.Add(-2*time.Hour))
	addAuditRows(t, db, "acme/app", events.TaskAdded, now.Add(-3*time.Hour))
	addAuditRows(t, db, "acme/app", events.ModeChanged, now.Add(-AuditEventsKeep+time.Hour))
	addAuditRows(t, db, "acme/app", events.ModeChanged, now.Add(-AuditEventsKeep-time.Hour)) // too old
	addAuditRows(t, db, "acme/app", events.ClaimGranted, now.Add(-30*time.Minute))           // not audit
	addAuditRows(t, db, "acme/other", events.SettingChanged, now.Add(-30*time.Minute))       // another repository

	got, next, err := db.AuditEvents(ctx, "ACME/app", "", 50, now)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []string
	for _, e := range got {
		kinds = append(kinds, e.Kind)
	}
	want := []string{events.SettingChanged, events.PRMerged, events.TaskAdded, events.ModeChanged}
	if strings.Join(kinds, " ") != strings.Join(want, " ") || next != "" {
		t.Fatalf("got %v, next %q; want %v and no next page", kinds, next, want)
	}
	if e := got[0]; e.Agent != "octo" || !e.At.Equal(now.Add(-time.Hour)) || e.At.Location() != time.UTC || e.Detail == "" {
		t.Fatalf("first event read back as %+v", e)
	}
	// A cursor that can't be read starts at the newest, never an error.
	for _, bad := range []AuditCursor{"x", "1-", "-1", "abc-2", "5-x", "0-1", "1-0", "-5-3"} {
		again, _, err := db.AuditEvents(ctx, "acme/app", bad, 50, now)
		if err != nil || len(again) != len(want) || again[0].Kind != events.SettingChanged {
			t.Errorf("cursor %q: %d events, %v; want the newest page", bad, len(again), err)
		}
	}
}

// Pages of limit join up: no event twice or missing, two events at the
// same time told apart by ID; limit is capped.
func TestAuditEventsPages(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	same := now.Add(-time.Hour)
	addAuditRows(t, db, "acme/app", events.SettingChanged, same, same, same)
	addAuditRows(t, db, "acme/app", events.PRMerged, same, now.Add(-2*time.Hour))
	addAuditRows(t, db, "acme/app", events.TaskRemoved, now.Add(-time.Minute), now.Add(-3*time.Hour))
	var all []int64
	if err := func() error {
		rows, err := db.pool.Query(ctx, `SELECT id FROM events ORDER BY at DESC, id DESC`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			all = append(all, id)
		}
		return rows.Err()
	}(); err != nil {
		t.Fatal(err)
	}
	var seen []string
	var cur AuditCursor
	for page := 0; ; page++ {
		got, next, err := db.AuditEvents(ctx, "acme/app", cur, 2, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) > 2 {
			t.Fatalf("page %d: %d events, want at most 2", page, len(got))
		}
		for _, e := range got {
			seen = append(seen, e.Kind+"@"+e.At.Format(time.RFC3339))
		}
		if next == "" {
			break
		}
		if page > 10 {
			t.Fatal("pages never end")
		}
		cur = next
	}
	if len(seen) != len(all) {
		t.Fatalf("read %d events over the pages, want %d: %v", len(seen), len(all), seen)
	}
	want := []string{
		events.TaskRemoved + "@" + now.Add(-time.Minute).Format(time.RFC3339),
		events.PRMerged + "@" + same.Format(time.RFC3339),
		events.SettingChanged + "@" + same.Format(time.RFC3339),
		events.SettingChanged + "@" + same.Format(time.RFC3339),
		events.SettingChanged + "@" + same.Format(time.RFC3339),
		events.PRMerged + "@" + now.Add(-2*time.Hour).Format(time.RFC3339),
		events.TaskRemoved + "@" + now.Add(-3*time.Hour).Format(time.RFC3339),
	}
	if strings.Join(seen, " ") != strings.Join(want, " ") {
		t.Fatalf("pages read\n %v\nwant\n %v", seen, want)
	}

	// limit is capped at AuditEventsMax, and less than 1 is the cap.
	many := make([]time.Time, AuditEventsMax+5)
	for i := range many {
		many[i] = now.Add(-time.Duration(i+10) * time.Hour)
	}
	addAuditRows(t, db, "acme/big", events.ModeChanged, many...)
	for _, limit := range []int{0, -1, AuditEventsMax + 1, 10000} {
		got, next, err := db.AuditEvents(ctx, "acme/big", "", limit, now)
		if err != nil || len(got) != AuditEventsMax || next == "" {
			t.Errorf("limit %d: %d events, next %q, %v; want %d and a next page", limit, len(got), next, err, AuditEventsMax)
		}
	}
	got, next, err := db.AuditEvents(ctx, "acme/big", "", 3, now)
	if err != nil || len(got) != 3 {
		t.Fatalf("limit 3: %d, %v", len(got), err)
	}
	rest, _, err := db.AuditEvents(ctx, "acme/big", next, AuditEventsMax, now)
	if err != nil || len(rest) != AuditEventsMax || !rest[0].At.Before(got[2].At) {
		t.Fatalf("after 3: %d events, %v", len(rest), err)
	}
}

// Every audit kind is read back from the database (#5083), so none of them
// lives only among a repository's newest events in memory: adding a kind
// to events.AuditKinds that this read leaves out fails here.
func TestAuditEventsReadsEveryKind(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	kinds := events.AuditKinds()
	for i, k := range kinds {
		addAuditRows(t, db, "acme/app", k, now.Add(-time.Duration(i+1)*time.Minute))
	}
	got, _, err := db.AuditEvents(ctx, "acme/app", "", AuditEventsMax, now)
	if err != nil {
		t.Fatal(err)
	}
	read := map[string]bool{}
	for _, e := range got {
		read[e.Kind] = true
	}
	for _, k := range kinds {
		if !read[k] {
			t.Errorf("%s is an audit kind but isn't read from the database", k)
		}
	}
}

// The index migration runs again without error and leaves the index the
// read uses.
func TestEventsAuditIndexMigration(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	b, err := migrations.ReadFile("migrations/0154_events_audit_index.sql")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		for _, q := range splitSQL(string(b)) {
			if _, err := db.pool.Exec(ctx, q); err != nil {
				t.Fatalf("%s: %v", q, err)
			}
		}
	}
	var def string
	if err := db.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'events_audit'`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "(lower(repo), kind, at DESC, id DESC)") {
		t.Errorf("events_audit = %s", def)
	}
}

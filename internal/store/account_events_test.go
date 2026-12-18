package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mergepace/mergepace/internal/events"
)

// Events that name a person (#2592): the events_by_person index covers
// by_person rows, and DeleteAccount's renames can use it; events_page_agent,
// which listed the kinds, is gone.
func TestEventsByPersonIndexed(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	var def string
	if err := db.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'events_by_person'`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "lower(agent)") || !strings.HasSuffix(def, "WHERE by_person") {
		t.Errorf("events_by_person = %s, want (lower(agent)) WHERE by_person", def)
	}
	var n int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM pg_indexes WHERE indexname = 'events_page_agent'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("events_page_agent still there (%d, %v)", n, err)
	}
	// Each rename reads the index, not every event.
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	for _, q := range accountRenames {
		if !strings.Contains(q, "UPDATE events ") {
			continue
		}
		q = strings.NewReplacer("@gone", "'x'", "@login", "'octo'", "@id", "1").Replace(q)
		var plan strings.Builder
		rows, err := tx.Query(ctx, "EXPLAIN "+q)
		if err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			plan.WriteString(line + "\n")
		}
		if rows.Close(); rows.Err() != nil {
			t.Fatal(rows.Err())
		}
		if !strings.Contains(plan.String(), "events_by_person") {
			t.Errorf("%s doesn't use events_by_person:\n%s", q, plan.String())
		}
	}
}

// Every event of a kind that names a person is saved with by_person, and
// others without; "Delete my account" renames the person's by_person rows,
// those an older copy writes (no by_person: migration 0107's trigger sets
// it for the kinds such a copy knows) included, and leaves agents' events
// with the same name alone.
func TestEventsByPersonRenamed(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	var list []events.Event
	for _, k := range events.ByPersonKinds() {
		list = append(list, events.Event{At: now, Repo: "acme/app", Kind: k, Agent: "octo"},
			events.Event{At: now, Repo: "acme/app", Kind: k, Agent: "Octo (access key)"},
			events.Event{At: now, Repo: "acme/app", Kind: k, Agent: "hubot"})
	}
	agents := []string{events.ClaimReleased, events.PROpened, events.Review, events.TaskAsked}
	for _, k := range agents {
		list = append(list, events.Event{At: now, Repo: "acme/app", Kind: k, Agent: "octo"})
	}
	if err := db.AddEvents(ctx, list, now); err != nil {
		t.Fatal(err)
	}
	byPerson := func(kind, agent string) bool {
		t.Helper()
		var b bool
		if err := db.pool.QueryRow(ctx, `SELECT bool_and(by_person) FROM events WHERE kind = $1 AND agent = $2`, kind, agent).Scan(&b); err != nil {
			t.Fatalf("%s %s: %v", kind, agent, err)
		}
		return b
	}
	for _, k := range events.ByPersonKinds() {
		if !byPerson(k, "octo") {
			t.Errorf("%s saved without by_person", k)
		}
	}
	for _, k := range agents {
		if byPerson(k, "octo") {
			t.Errorf("%s saved with by_person", k)
		}
	}
	// An older copy (before migration 0107) writes no by_person, for each
	// kind it renamed then.
	old := []string{
		"launcher_added", "launcher_removed", "launcher_paused", "launcher_resumed", "launcher_tier_changed", "launcher_roles_changed",
		"launch_budget_changed", "launch_paused", "launch_resumed", "worker_key_made", "worker_key_twice",
		"paused_everything", "resumed_everything", "pause_until_changed", "agent_paused", "agent_resumed",
		"mode_changed", "agent_merged_in_hand_out", "token_cancelled_all", "usage_report_ignored", "ci_fixed",
		"integration_added", "integration_changed", "integration_removed", "integration_secret_set", "integration_secret_removed", "integration_tested",
		"run_stopped", "launcher_tested", "setting_changed",
	}
	for _, k := range old {
		if _, err := db.pool.Exec(ctx, `INSERT INTO events (at, repo, kind, agent) VALUES ($1, 'acme/old', $2, 'OCTO'), ($1, 'acme/old', $2, 'octo (access key)')`, now, k); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO events (at, repo, kind, agent) VALUES ($1, 'acme/old', 'claim_released', 'octo')`, now); err != nil {
		t.Fatal(err)
	}

	if _, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"}); err != nil {
		t.Fatal(err)
	}
	left := func(q string, args ...any) []string {
		t.Helper()
		rows, err := db.pool.Query(ctx, `SELECT repo || ' ' || kind || ' ' || agent FROM events WHERE `+q+` ORDER BY 1`, args...)
		if err != nil {
			t.Fatal(err)
		}
		got, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := left(`lower(agent) LIKE 'octo%' AND kind <> ALL($1)`, agents); len(got) != 0 {
		t.Errorf("not renamed: %q", got)
	}
	// One row of each by_person kind, plus one of each kind the older copy
	// wrote: kinds added after 0107 make the first list longer than old.
	kinds := len(events.ByPersonKinds())
	if got, want := len(left(`agent = $1`, DeletedAccount)), kinds+len(old); got != want {
		t.Errorf("%d renamed by login, want %d", got, want)
	}
	if got, want := len(left(`agent = $1`, DeletedAccount+" (access key)")), kinds+len(old); got != want {
		t.Errorf("%d renamed as access key, want %d", got, want)
	}
	if got, want := len(left(`agent = 'hubot'`)), kinds; got != want {
		t.Errorf("hubot's events: %d left, want %d", got, want)
	}
	if got, want := len(left(`agent = 'octo'`)), len(agents)+1; got != want {
		t.Errorf("agent octo's events: %d left, want %d: %q", got, want, left(`agent = 'octo'`))
	}
}

// "Delete my account" renames by account ID where an event keeps one
// (#2335): someone deletes their account and signs in again with the
// same login as a new account, which records events of its own. The
// deleted account's events are renamed, those with its ID whatever their
// agent reads, and those with no ID by the login as before; the new
// account's, with the same login, are left alone.
func TestEventsRenamedByAccountID(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Second)
	kind := events.ByPersonKinds()[0]
	ev := func(agent string, id int64) events.Event {
		return events.Event{At: now, Repo: "acme/app", Kind: kind, Agent: agent, AccountID: id}
	}
	if err := db.AddEvents(ctx, []events.Event{
		ev("octo", 1), ev("octo (access key)", 1),
		ev("octo-renamed", 1), // the account's, under a login it had later
		ev("Octo", 0), ev("octo (access key)", 0),
		ev("octo", 2), ev("octo (access key)", 2), // the new account
		ev("hubot", 3), ev("hubot", 0),
	}, now); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	rows, err := db.pool.Query(ctx, `SELECT account_id FROM events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	if ids, err = pgx.CollectRows(rows, pgx.RowTo[int64]); err != nil {
		t.Fatal(err)
	}
	if want := []int64{1, 1, 1, 0, 0, 2, 2, 3, 0}; !slices.Equal(ids, want) {
		t.Errorf("account_id saved %v, want %v", ids, want)
	}
	// Read back with the ID, so the log's copy and the database's compare
	// equal.
	got, err := db.Events().Recent(ctx, "acme/app", 20, now)
	if err != nil {
		t.Fatal(err)
	}
	read := map[int64]int{}
	for _, e := range got {
		read[e.AccountID]++
	}
	if read[1] != 3 || read[2] != 2 || read[3] != 1 || read[0] != 3 {
		t.Errorf("read back by account %v", read)
	}

	for range 2 { // running it again finds nothing more to do
		if _, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"}); err != nil {
			t.Fatal(err)
		}
	}
	rows, err = db.pool.Query(ctx, `SELECT account_id || ' ' || agent FROM events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	gone, key := DeletedAccount, DeletedAccount+" (access key)"
	want := []string{
		"1 " + gone, "1 " + key, "1 " + gone,
		"0 " + gone, "0 " + key,
		"2 octo", "2 octo (access key)",
		"3 hubot", "0 hubot",
	}
	if !slices.Equal(left, want) {
		t.Errorf("after deleting account 1:\n got %q\nwant %q", left, want)
	}
}

// Migration 0126 adds account_id to an existing events table: rows saved
// before it read 0 (not known, renamed by login), and it runs again
// safely.
func TestEventsAccountIDMigration(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	// As before the migration.
	if _, err := db.pool.Exec(ctx, `ALTER TABLE events DROP COLUMN account_id`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.pool.Exec(ctx, `INSERT INTO events (at, repo, kind, agent, by_person) VALUES ($1, 'acme/app', 'mode_changed', 'octo', true)`, time.Now()); err != nil {
		t.Fatal(err)
	}
	b, err := migrations.ReadFile("migrations/0126_events_account_id.sql")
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
	var id int64
	if err := db.pool.QueryRow(ctx, `SELECT account_id FROM events`).Scan(&id); err != nil || id != 0 {
		t.Errorf("old row's account_id = %d, %v; want 0", id, err)
	}
	var def string
	if err := db.pool.QueryRow(ctx, `SELECT indexdef FROM pg_indexes WHERE indexname = 'events_by_person_account'`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(def, "(account_id)") || !strings.HasSuffix(def, "WHERE by_person") {
		t.Errorf("events_by_person_account = %s, want (account_id) WHERE by_person", def)
	}
	if _, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"}); err != nil {
		t.Fatal(err)
	}
	var agent string
	if err := db.pool.QueryRow(ctx, `SELECT agent FROM events`).Scan(&agent); err != nil || agent != DeletedAccount {
		t.Errorf("old row's agent = %q, %v; want renamed by login", agent, err)
	}
}

// Migration 0107 marks the rows saved before it (backfill), and runs again
// safely: a row of a kind that names a person, saved without by_person,
// has it after, and one of another kind doesn't.
func TestEventsByPersonBackfill(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	now := time.Now().UTC()
	if _, err := db.pool.Exec(ctx, `INSERT INTO events (at, repo, kind, agent) VALUES ($1, 'acme/app', 'mode_changed', 'octo'), ($1, 'acme/app', 'claim_granted', 'octo')`, now); err != nil {
		t.Fatal(err)
	}
	// As saved before the column was there.
	if _, err := db.pool.Exec(ctx, `UPDATE events SET by_person = false`); err != nil {
		t.Fatal(err)
	}
	b, err := migrations.ReadFile("migrations/0107_events_by_person.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range splitSQL(string(b)) {
		if _, err := db.pool.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for kind, want := range map[string]bool{"mode_changed": true, "claim_granted": false} {
		var got bool
		if err := db.pool.QueryRow(ctx, `SELECT by_person FROM events WHERE kind = $1`, kind).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s: by_person %v, want %v", kind, got, want)
		}
	}
}

// A kind added to events.ByPerson is renamed by "Delete my account" with
// no migration and no change to the index (#2592). Not parallel: it swaps
// eventByPerson.
func TestEventsByPersonNewKind(t *testing.T) {
	db := testDB(t)
	ctx := context.Background()
	was := eventByPerson
	t.Cleanup(func() { eventByPerson = was })
	eventByPerson = func(kind string) bool { return kind == "made_up_kind" || was(kind) }
	now := time.Now().UTC()
	if err := db.AddEvents(ctx, []events.Event{
		{At: now, Repo: "acme/app", Kind: "made_up_kind", Agent: "octo"},
		{At: now, Repo: "acme/app", Kind: "other_made_up_kind", Agent: "octo"},
	}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := db.DeleteAccount(ctx, Account{ID: 1, Login: "octo"}); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]string{"made_up_kind": DeletedAccount, "other_made_up_kind": "octo"} {
		var agent string
		if err := db.pool.QueryRow(ctx, `SELECT agent FROM events WHERE kind = $1`, kind).Scan(&agent); err != nil {
			t.Fatal(err)
		}
		if agent != want {
			t.Errorf("%s: agent %q, want %q", kind, agent, want)
		}
	}
}

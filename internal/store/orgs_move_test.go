package store

import (
	"context"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/mergepace/mergepace/internal/levels"
)

// orgsHistoryMigration is migration 0159's file name.
const orgsHistoryMigration = "migrations/0159_orgs_history_accounts.sql"

// A code account known only from settings history (#5275) gets an
// organization and link, named as store.freeName names one (a 70
// character host configuration ID included), and its history shows under
// it; an account already moved is untouched, and running the migration
// again changes nothing.
func TestOrgsHistoryAccountsMigration(t *testing.T) {
	t.Parallel()
	db := testDB(t)
	ctx := context.Background()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := db.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	longHost := strings.Repeat("h", 66) + ".com" // 70 characters
	longKey := OrgKey(longHost, "1")
	// Already moved: fabrikam, with its history under its organization.
	exec(`INSERT INTO orgs (id, name, slug) VALUES
		('01900000-0000-7000-8000-0000000000a1', 'fabrikam', 'fabrikam'),
		('01900000-0000-7000-8000-0000000000a2', $1, 'taken')`, longKey[:60])
	exec(`INSERT INTO org_links (host, owner_id, org_id) VALUES ('github.com', '100', '01900000-0000-7000-8000-0000000000a1')`)
	// Known only from history: github.com:700 (a setting since removed),
	// and an account on a 70 character host whose name base is taken.
	exec(`INSERT INTO level_settings_history (level_kind, level_key, setting, version, value_before, by_login, summary) VALUES
		('org', '01900000-0000-7000-8000-0000000000a1', 'label', 2, '"todo"', 'alice', 'Task label: todo.'),
		('org', 'github.com:700', 'label', 1, NULL, 'bob', 'Task label: ready.'),
		('org', 'github.com:700', 'label', 2, '"ready"', 'bob', 'Task label removed.'),
		('org', $1, 'label', 1, NULL, 'carol', 'Task label: ready.')`, longKey)

	// What freeName names the long host's organization.
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	wantLong, err := freeName(ctx, tx, longKey[:60], longHost)
	tx.Rollback(ctx) //nolint:errcheck
	if err != nil {
		t.Fatal(err)
	}
	if wantLong == longKey[:60] || len([]rune(wantLong)) > 60 {
		t.Fatalf("freeName gave %q; the test needs a suffixed name", wantLong)
	}

	sql, err := fs.ReadFile(migrations, orgsHistoryMigration)
	if err != nil {
		t.Fatal(err)
	}
	exec(string(sql))

	type made struct{ host, owner, id, name, slug string }
	snapshot := func() string {
		t.Helper()
		rows, err := db.pool.Query(ctx, `SELECT l.host, l.owner_id, o.id::text, o.name, o.slug FROM org_links l JOIN orgs o ON o.id = l.org_id ORDER BY l.host, l.owner_id`)
		if err != nil {
			t.Fatal(err)
		}
		var got []made
		for rows.Next() {
			var m made
			if err := rows.Scan(&m.host, &m.owner, &m.id, &m.name, &m.slug); err != nil {
				t.Fatal(err)
			}
			got = append(got, m)
		}
		var keys []string
		hrows, err := db.pool.Query(ctx, `SELECT level_key || '/' || version FROM level_settings_history WHERE level_kind = 'org' ORDER BY 1`)
		if err != nil {
			t.Fatal(err)
		}
		for hrows.Next() {
			var k string
			if err := hrows.Scan(&k); err != nil {
				t.Fatal(err)
			}
			keys = append(keys, k)
		}
		var n int
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM orgs`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return fmt.Sprint(got, keys, n)
	}
	first := snapshot()

	o700, ok, err := db.OrgOfAccount(ctx, "github.com", "700")
	if err != nil || !ok {
		t.Fatalf("github.com:700 has no organization: %v, %v", ok, err)
	}
	if o700.Name != "github.com 700" || o700.Slug != "github-com-700" {
		t.Fatalf("github.com:700's organization = %+v; want github.com 700, github-com-700", o700)
	}
	h, err := db.History(ctx, levels.Ref{Kind: levels.Org, ID: OrgKey("github.com", "700")}, levels.Label)
	if err != nil || len(h) != 2 || h[0].Version != 2 || h[0].By.Login != "bob" {
		t.Fatalf("github.com:700's history = %+v, %v; want its 2 rows", h, err)
	}
	long, ok, err := db.OrgOfAccount(ctx, longHost, "1")
	if err != nil || !ok {
		t.Fatalf("the long host's account has no organization: %v, %v", ok, err)
	}
	if long.Name != wantLong {
		t.Fatalf("the long host's organization is named %q; freeName names it %q", long.Name, wantLong)
	}
	if h, err := db.History(ctx, levels.Ref{Kind: levels.Org, ID: longKey}, levels.Label); err != nil || len(h) != 1 {
		t.Fatalf("the long host's history = %+v, %v; want its row", h, err)
	}
	// fabrikam is untouched.
	fabrikam, ok, err := db.OrgOfAccount(ctx, "github.com", "100")
	if err != nil || !ok || fabrikam.ID != "01900000-0000-7000-8000-0000000000a1" || fabrikam.Name != "fabrikam" {
		t.Fatalf("fabrikam's organization = %+v, %v, %v; want it unchanged", fabrikam, ok, err)
	}
	if h, err := db.History(ctx, levels.Ref{Kind: levels.Org, ID: OrgKey("github.com", "100")}, levels.Label); err != nil || len(h) != 1 {
		t.Fatalf("fabrikam's history = %+v, %v; want its row", h, err)
	}
	var left int
	if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM level_settings_history WHERE level_kind = 'org' AND level_key LIKE '%:%'`).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d history rows still keyed by a code account, %v", left, err)
	}

	// Again: nothing changes.
	exec(string(sql))
	if again := snapshot(); again != first {
		t.Fatalf("running it again changed:\n%s\nto\n%s", first, again)
	}
}

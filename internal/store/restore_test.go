package store

import (
	"context"
	"fmt"
	"io/fs"
	neturl "net/url"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/events"
)

// TestRestoreKeepsRowsAndSkipsMigrations is the restore drill from
// docs/hosting.md in miniature: dump a database with pg_dump, restore it
// into a fresh one with pg_restore, start Mergepace on it. No migration
// runs again and the rows read back.
func TestRestoreKeepsRowsAndSkipsMigrations(t *testing.T) {
	t.Parallel()

	base := os.Getenv("MERGEPACE_TEST_DATABASE_URL")
	if base == "" {
		t.Skip("MERGEPACE_TEST_DATABASE_URL not set")
	}
	for _, tool := range []string{"pg_dump", "pg_restore"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s is not installed", tool)
		}
	}
	ctx := context.Background()
	src := testDB(t)

	at := time.Now().UTC().Truncate(time.Millisecond)
	want := []events.Event{{At: at, Repo: "acme/app", Kind: "claim_granted", Agent: "a-1", Task: "#7", PR: 3, Detail: "restore me"}}
	if err := src.AddEvents(ctx, want, at); err != nil {
		t.Fatal(err)
	}
	var applied []string
	rows, err := src.pool.Query(ctx, "SELECT name FROM schema_migrations ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	applied, err = pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}

	// Dump the source database.
	srcName := src.pool.Config().ConnConfig.Database
	u, _ := neturl.Parse(base)
	u.Path = "/" + srcName
	dump := filepath.Join(t.TempDir(), "backup.dump")
	if out, err := exec.Command("pg_dump", "--format=custom", "--file="+dump, u.String()).CombinedOutput(); err != nil {
		t.Fatalf("pg_dump: %v\n%s", err, out)
	}

	// Restore into a new, empty database.
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close(ctx)
	name := fmt.Sprintf("mp_restore_%d", time.Now().UnixNano())
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)") })
	u.Path = "/" + name
	if out, err := exec.Command("pg_restore", "--no-owner", "--dbname="+u.String(), dump).CombinedOutput(); err != nil {
		t.Fatalf("pg_restore: %v\n%s", err, out)
	}

	// Start on the restored database: Open runs the migrations.
	dst, err := Open(ctx, u.String())
	if err != nil {
		t.Fatalf("open after restore: %v", err)
	}
	defer dst.Close()

	rows, err = dst.pool.Query(ctx, "SELECT name FROM schema_migrations ORDER BY name")
	if err != nil {
		t.Fatal(err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	files, _ := fs.Glob(migrations, "migrations/*.sql")
	if len(got) != len(files) || len(got) != len(applied) {
		t.Fatalf("%d migrations recorded after restore, %d before, %d files: a migration ran twice or was lost", len(got), len(applied), len(files))
	}
	for i := range got {
		if got[i] != applied[i] {
			t.Errorf("migration %d: %q after restore, %q before", i, got[i], applied[i])
		}
	}

	// The rows read back.
	evs, err := dst.RecentEvents(ctx, 10, 10, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Detail != "restore me" || evs[0].PR != 3 || !evs[0].At.Equal(at) {
		t.Fatalf("events after restore: %+v, want %+v", evs, want)
	}
	// A second start changes nothing.
	if err := dst.migrate(ctx); err != nil {
		t.Fatalf("migrate again: %v", err)
	}
}

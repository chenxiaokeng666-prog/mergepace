// Package testdb gives tests a fresh PostgreSQL database quickly: the
// schema is built once into a template database, and each test gets a
// copy of it (CREATE DATABASE ... TEMPLATE), which takes milliseconds
// instead of running every migration again.
//
// Tests need MERGEPACE_TEST_DATABASE_URL (CI sets it to a throwaway
// PostgreSQL); without it they skip.
package testdb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	neturl "net/url"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// EnvVar names the server tests make their databases in.
const EnvVar = "MERGEPACE_TEST_DATABASE_URL"

// lockID serializes building a template across test processes (go test
// runs packages in parallel), on the admin database.
const lockID = 0x6d70746d // "mptm"

var (
	mu        sync.Mutex
	templates = map[string]error{} // template name → build error, once built
	seq       atomic.Int64
)

// AdminURL is the server's URL, or skips the test when it isn't set.
func AdminURL(t testing.TB) string {
	t.Helper()
	u := os.Getenv(EnvVar)
	if u == "" {
		t.Skip(EnvVar + " not set")
	}
	return u
}

// Fresh makes a new database that is a copy of the template named key,
// dropped when the test ends, and returns its URL. The template is built
// once (per server, and kept between runs) by calling build with an empty
// database's URL; key must change whenever what build does changes, such
// as a hash of the migrations. build must close its connections before it
// returns.
func Fresh(t testing.TB, key string, build func(ctx context.Context, url string) error) string {
	t.Helper()
	return FreshWith(t, key, "", build)
}

// FreshWith is Fresh for a template made with CREATE DATABASE options (an
// encoding or locale, as in "TEMPLATE template0 ENCODING 'UTF8' ..."): the
// template is built once per key and options, and each copy keeps them.
func FreshWith(t testing.TB, key, options string, build func(ctx context.Context, url string) error) string {
	t.Helper()
	admin := AdminURL(t)
	ctx := context.Background()
	tmpl := "mp_tmpl_" + key
	if options != "" {
		sum := sha256.Sum256([]byte(options))
		tmpl += "_" + hex.EncodeToString(sum[:6])
	}
	if err := ensureTemplate(ctx, admin, tmpl, options, build); err != nil {
		t.Fatalf("building the test database template: %v", err)
	}
	name := fmt.Sprintf("mp_t_%d_%d_%d", os.Getpid(), time.Now().UnixNano(), seq.Add(1))
	if err := exec(ctx, admin, "CREATE DATABASE "+name+" TEMPLATE "+tmpl); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { exec(context.Background(), admin, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)") }) //nolint:errcheck
	return withDB(admin, name)
}

// ensureTemplate builds the template once per process, and once per server
// across processes.
func ensureTemplate(ctx context.Context, admin, tmpl, options string, build func(context.Context, string) error) error {
	mu.Lock()
	defer mu.Unlock()
	if err, done := templates[tmpl]; done {
		return err
	}
	err := buildTemplate(ctx, admin, tmpl, options, build)
	templates[tmpl] = err
	return err
}

func buildTemplate(ctx context.Context, admin, tmpl, options string, build func(context.Context, string) error) error {
	c, err := pgx.Connect(ctx, admin)
	if err != nil {
		return err
	}
	defer c.Close(context.Background())
	// Try again rather than block in pg_advisory_lock, as the store's
	// migrations do.
	for {
		var got bool
		if err := c.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", lockID).Scan(&got); err != nil {
			return err
		}
		if got {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	defer c.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", lockID) //nolint:errcheck
	var exists bool
	if err := c.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", tmpl).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	// Build under another name and rename, so a failed build never leaves
	// a half-made template behind.
	building := fmt.Sprintf("%s_b%d", tmpl, os.Getpid())
	c.Exec(ctx, "DROP DATABASE IF EXISTS "+building+" WITH (FORCE)") //nolint:errcheck
	if _, err := c.Exec(ctx, "CREATE DATABASE "+building+" "+options); err != nil {
		return err
	}
	if err := build(ctx, withDB(admin, building)); err != nil {
		c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+building+" WITH (FORCE)") //nolint:errcheck
		return err
	}
	_, err = c.Exec(ctx, "ALTER DATABASE "+building+" RENAME TO "+tmpl)
	return err
}

// exec runs one statement on a new connection to the server, trying again
// for a few seconds while the template is briefly in use.
func exec(ctx context.Context, admin, sql string) error {
	deadline := time.Now().Add(10 * time.Second)
	for {
		c, err := pgx.Connect(ctx, admin)
		if err != nil {
			return err
		}
		_, err = c.Exec(ctx, sql)
		c.Close(context.Background())
		var pg *pgconn.PgError
		// 55006: "source database is being accessed by other users".
		if err == nil || !errors.As(err, &pg) || pg.Code != "55006" || time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func withDB(admin, name string) string {
	u, _ := neturl.Parse(admin)
	u.Path = "/" + name
	return u.String()
}

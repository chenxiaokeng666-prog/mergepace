package store

import (
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// waitSafety is how long a test waits for an event that has to happen (a
// session reaching its lock wait): a safety net far longer than any run
// needs, so only a broken run reaches it.
const waitSafety = time.Minute

// advisoryWaitCount counts the sessions waiting for an advisory lock in the
// current database.
const advisoryWaitCount = `SELECT count(*) FROM pg_locks WHERE locktype = 'advisory' AND NOT granted
	AND database = (SELECT oid FROM pg_database WHERE datname = current_database())`

// sessionLockWaitCount counts the sessions waiting for a row or table lock
// whose query starts with prefix.
const sessionLockWaitCount = `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
	AND wait_event_type = 'Lock' AND query LIKE $1`

// waitForCount asks countSQL (a query that returns one number, with args)
// until it returns at least n: the event a test waits for, such as a session
// that has reached its lock wait. It returns false when done already holds a
// result (the call it watches finished without waiting, left unread for the
// caller), and fails the test when the event never comes. The queries
// themselves are the pace: nothing sleeps.
func waitForCount[T any](t testing.TB, db *DB, done <-chan T, n int, countSQL string, args ...any) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), waitSafety)
	defer cancel()
	for {
		if len(done) > 0 {
			return false
		}
		var got int
		if err := db.pool.QueryRow(ctx, countSQL, args...).Scan(&got); err != nil {
			t.Fatalf("waiting for a lock wait: %v", err)
		}
		if got >= n {
			return true
		}
	}
}

// waitForAdvisoryWaiters waits until n sessions wait for an advisory lock
// (see waitForCount for the result).
func waitForAdvisoryWaiters[T any](t testing.TB, db *DB, done <-chan T, n int) bool {
	t.Helper()
	return waitForCount(t, db, done, n, advisoryWaitCount)
}

// lineSignal passes what is written to w and closes seen once a write holds
// contains: an event for a test to wait on instead of polling a log.
type lineSignal struct {
	w        io.Writer
	contains string
	seen     chan struct{}
	once     sync.Once
}

func (l *lineSignal) Write(b []byte) (int, error) {
	n, err := l.w.Write(b)
	if strings.Contains(string(b), l.contains) {
		l.once.Do(func() { close(l.seen) })
	}
	return n, err
}

// countBudget is the time the batch deadline test gives a count's
// statements: the database's own statement timeout, so it is real time that
// no clock here can move.
const countBudget = time.Second

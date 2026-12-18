package store

// One server copy at a time (#920): a background loop that must not run on
// two copies at once runs while its copy holds the loop's advisory lock,
// and passes to another copy when that one stops or loses its database
// connection.

import (
	"context"
	"hash/fnv"
	"log/slog"
	"math/rand/v2"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/safe"
)

// AloneEvery is about how often a copy that doesn't run a loop tries to
// take it over, and how often the copy running it checks that its lock
// still holds (each wait is between half and one and a half of it, so
// copies started together don't ask together).
const AloneEvery = 30 * time.Second

// LoopLockKey is the advisory lock key of background loop name: a hash of
// the lower-case name, apart from the dispatcher's (RepoLockKey) and the
// stats refresh's (StatsLockKey).
func LoopLockKey(name string) int64 {
	h := fnv.New64a()
	h.Write([]byte("mergepace loop " + strings.ToLower(strings.TrimSpace(name))))
	return int64(h.Sum64())
}

// TryLoopLock takes background loop name's lock without waiting, on the
// lock connection the dispatcher's locks use (see TryRepoLock): ok is
// false, with no error, when another copy (or this one) holds it.
func (db *DB) TryLoopLock(ctx context.Context, name string) (*RepoLock, bool, error) {
	return db.tryLock(ctx, LoopLockKey(name))
}

// TryCheckLock takes the lock of the merge rules check of pull request pr
// in repo without waiting, so one copy at a time checks it and posts the
// result. The lock is on the lock connection the dispatcher's locks use.
func (db *DB) TryCheckLock(ctx context.Context, repo string, pr int) (*RepoLock, bool, error) {
	return db.tryLock(ctx, LoopLockKey("merge check "+strings.ToLower(repo)+"#"+strconv.Itoa(pr)))
}

// Alive reports whether the lock still holds, asking the database (within
// lockTimeout): false when it was let go, or its connection closed or
// doesn't answer. A connection that doesn't answer is closed, and so every
// lock on it is let go (RepoLock.Held then says so), as PostgreSQL does
// with a session that went away.
func (k *RepoLock) Alive(ctx context.Context) bool {
	l := k.l
	qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), lockTimeout)
	defer cancel()
	l.mu.Lock()
	defer l.mu.Unlock()
	l.dropClosed()
	if l.conn == nil || l.conn != k.conn || !l.held[k.key] {
		return false
	}
	var ok bool
	if err := l.conn.QueryRow(qctx, "SELECT true").Scan(&ok); err != nil || !ok {
		l.closeConn()
		return false
	}
	return true
}

// aloneLock is a held loop lock: a *RepoLock, or a fake in tests.
type aloneLock interface {
	Alive(ctx context.Context) bool
	Unlock()
}

// RunAlone runs loop while this server copy holds background loop name's
// lock, until ctx ends. db gives the database; nil while it isn't open,
// and then the loop doesn't run here, since whether another copy runs it
// can't be told. Each wait (AloneEvery, spread) it either tries to take
// the lock, or checks the lock it holds: once the lock is lost (the
// connection broke), loop's context ends, and another copy takes it over
// at its next try. When ctx ends, the lock is let go first, so another
// copy can take the loop over at once (scale down), then RunAlone waits
// for loop to return. A loop that returns by itself ends RunAlone. A
// loop that panics is run again (safe.Restart) while
// the lock holds.
//
// loop must return soon after its context ends: RunAlone waits for it, so
// a loop that ignores its context (a sleep or a call without ctx) blocks
// shutdown, and keeps the loop's work going on this copy after another
// copy has taken it over.
func RunAlone(ctx context.Context, name string, db func() *DB, loop func(context.Context), log *slog.Logger) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	a := alone{name: name, every: AloneEvery, log: log, wait: Spread, loop: loop,
		try: func(ctx context.Context) (aloneLock, bool) {
			d := db()
			if d == nil {
				return nil, false
			}
			l, ok, err := d.TryLoopLock(ctx, name)
			if err != nil {
				if ctx.Err() == nil {
					log.Warn("couldn't ask the database which server copy runs this; trying again soon", "loop", name, "err", err)
				}
				return nil, false
			}
			if !ok {
				return nil, false
			}
			return l, true
		}}
	a.run(ctx)
}

// Spread is a wait of half to one and a half of d, so copies started
// together don't ask together.
func Spread(d time.Duration) time.Duration {
	return d/2 + rand.N(d)
}

// alone is RunAlone's state: its parts are fields so tests can replace
// them.
type alone struct {
	name  string
	every time.Duration
	try   func(ctx context.Context) (aloneLock, bool)
	wait  func(time.Duration) time.Duration
	loop  func(context.Context)
	log   *slog.Logger
}

func (a alone) run(ctx context.Context) {
	for {
		if lock, ok := a.try(ctx); ok && a.hold(ctx, lock) {
			return // the loop ended by itself: it has nothing to run
		}
		if !a.sleep(ctx) {
			return
		}
	}
}

// hold runs the loop while lock holds, or until ctx ends. ended is true
// when the loop returned by itself.
func (a alone) hold(ctx context.Context, lock aloneLock) (ended bool) {
	a.log.Info("running on this server copy", "loop", a.name)
	lctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		safe.Restart(lctx, a.name, a.loop)
	}()
	defer func() {
		cancel()
		lock.Unlock() // first, so another copy can take over at once
		<-done
	}()
	for {
		t := time.NewTimer(a.wait(a.every))
		select {
		case <-ctx.Done():
			t.Stop()
			return false
		case <-done:
			t.Stop()
			return ctx.Err() == nil
		case <-t.C:
		}
		if !lock.Alive(ctx) {
			if ctx.Err() == nil {
				a.log.Warn("lost the database lock; another server copy takes this over", "loop", a.name)
			}
			return false
		}
	}
}

// sleep waits one spread interval; false when ctx ended first.
func (a alone) sleep(ctx context.Context) bool {
	t := time.NewTimer(a.wait(a.every))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// One leader copy per repository (#3953): every decision for a repository
// (merge checks and what they do: the brake, merges, branch updates) is
// made on the copy that holds its leader lock. A copy keeps the lock once
// it has taken it, and loses it when it stops or its lock connection
// breaks; work another copy is given for the repository is passed to the
// leader through leader_handoffs.

// TryLeadLock takes repo's leader lock without waiting, on the lock
// connection the dispatcher's locks use (see TryRepoLock): ok is false,
// with no error, when another copy (or this one) holds it.
func (db *DB) TryLeadLock(ctx context.Context, repo string) (*RepoLock, bool, error) {
	return db.tryLock(ctx, LoopLockKey("leader "+strings.ToLower(repo)))
}

// HandoffChannel is the channel HandOff notifies, with the repository's
// lower-case name as the payload, so its leader takes the work at once.
const HandoffChannel = "leader_handoff"

// Handoff is work passed to a repository's leader (leader_handoffs): a
// verified webhook delivery (Kind "webhook": Event, Delivery, Body) or a
// merge rules check (Kind "check": PR, FromEvent, Force).
type Handoff struct {
	ID        int64
	Repo      string // owner/name as given (taken by its lower case)
	Kind      string
	Event     string
	Delivery  string
	Body      []byte
	PR        int
	FromEvent bool
	Force     bool
	Tries     int
	Created   time.Time
}

// The kinds of Handoff.
const (
	HandoffWebhook = "webhook"
	HandoffCheck   = "check"
)

// HandOff saves h for its repository's leader, to take from notBefore,
// and notifies HandoffChannel in the same transaction.
func (db *DB) HandOff(ctx context.Context, h Handoff, notBefore time.Time) error {
	key := strings.ToLower(h.Repo)
	if h.Created.IsZero() {
		h.Created = notBefore
	}
	tx, err := db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO leader_handoffs
		(repo, name, kind, event, delivery, body, pr, from_event, force, tries, created_at, not_before)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`,
		key, h.Repo, h.Kind, h.Event, h.Delivery, h.Body, h.PR, h.FromEvent, h.Force, h.Tries, h.Created, notBefore); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_notify($1, $2)`, HandoffChannel, key); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// TakeHandoffs takes (deletes and returns) at most n handoffs of repos due
// by now, oldest first. Each is taken by one caller only, even when two
// copies ask at once.
func (db *DB) TakeHandoffs(ctx context.Context, repos []string, now time.Time, n int) ([]Handoff, error) {
	if len(repos) == 0 || n <= 0 {
		return nil, nil
	}
	lower := make([]string, len(repos))
	for i, r := range repos {
		lower[i] = strings.ToLower(r)
	}
	rows, err := db.pool.Query(ctx, `DELETE FROM leader_handoffs WHERE id IN (
		SELECT id FROM leader_handoffs WHERE repo = ANY($1) AND not_before <= $2
		ORDER BY id LIMIT $3 FOR UPDATE SKIP LOCKED)
		RETURNING id, name, kind, event, delivery, body, pr, from_event, force, tries, created_at`, lower, now, n)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Handoff, error) {
		var h Handoff
		err := row.Scan(&h.ID, &h.Repo, &h.Kind, &h.Event, &h.Delivery, &h.Body, &h.PR, &h.FromEvent, &h.Force, &h.Tries, &h.Created)
		return h, err
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	return list, nil
}

// HandoffRepos lists at most n repositories (lower case) with a handoff
// due by now that was saved before waiting: work nobody has taken, so
// perhaps no copy leads them now.
func (db *DB) HandoffRepos(ctx context.Context, waiting, now time.Time, n int) ([]string, error) {
	rows, err := db.pool.Query(ctx, `SELECT DISTINCT repo FROM leader_handoffs
		WHERE not_before <= $1 AND created_at < $2 LIMIT $3`, now, waiting, n)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// DropOldHandoffs deletes handoffs saved before before (at most a batch).
func (db *DB) DropOldHandoffs(ctx context.Context, before time.Time) (int64, error) {
	tag, err := db.pool.Exec(ctx, `DELETE FROM leader_handoffs WHERE id IN (
		SELECT id FROM leader_handoffs WHERE created_at < $1 LIMIT 1000)`, before)
	return tag.RowsAffected(), err
}

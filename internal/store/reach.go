package store

import (
	"context"
	"errors"
	"net"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pooler is what the store asks of its connection pool: the part of
// *pgxpool.Pool it uses, so a DB made by Reach can stand in for one.
type pooler interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Begin(ctx context.Context) (pgx.Tx, error)
	BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error)
	Acquire(ctx context.Context) (*pgxpool.Conn, error)
	CopyFrom(ctx context.Context, table pgx.Identifier, cols []string, src pgx.CopyFromSource) (int64, error)
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
	Ping(ctx context.Context) error
	Config() *pgxpool.Config
	Close()
}

// ErrNotOpen is what a call on a DB that isn't open answers, before
// anything is sent to the database. The server sets it to the error its
// pages already answer with (web.ErrNoDatabase), once at start.
var ErrNotOpen = errors.New("the database isn't open yet")

// Follow makes db reach the DB open() answers at the moment of each call;
// while open() answers nil, every call fails with notOpen (ErrNotOpen when
// nil), and nothing is sent to the database. Code that is made before the
// database is connected embeds a DB and calls Follow, so it needs no
// method per call that only forwards it. Call it before db is used; Close
// on db does nothing to the DB it reaches.
func (db *DB) Follow(open func() *DB, notOpen error) {
	db.pool = poolRef{open: open, err: notOpen}
	db.root = open
}

// poolRef is the connection pool of a DB: the pool itself, the pool of
// the DB it follows, or nothing (a DB that isn't open). Its zero value is
// ready to use.
type poolRef struct {
	p    *pgxpool.Pool
	open func() *DB
	err  error
}

// get is the pool to use now, or nil while there is none.
func (r poolRef) get() pooler {
	if r.p != nil {
		return r.p
	}
	if r.open != nil {
		if db := r.open(); db != nil {
			return db.pool.get()
		}
	}
	return nil
}

func (r poolRef) notOpen() error {
	if r.err != nil {
		return r.err
	}
	return ErrNotOpen
}

func (r poolRef) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if p := r.get(); p != nil {
		return p.Exec(ctx, sql, args...)
	}
	return pgconn.CommandTag{}, r.notOpen()
}

func (r poolRef) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if p := r.get(); p != nil {
		return p.Query(ctx, sql, args...)
	}
	return nil, r.notOpen()
}

func (r poolRef) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if p := r.get(); p != nil {
		return p.QueryRow(ctx, sql, args...)
	}
	return failedRow{r.notOpen()}
}

func (r poolRef) Begin(ctx context.Context) (pgx.Tx, error) {
	if p := r.get(); p != nil {
		return p.Begin(ctx)
	}
	return nil, r.notOpen()
}

func (r poolRef) BeginTx(ctx context.Context, opts pgx.TxOptions) (pgx.Tx, error) {
	if p := r.get(); p != nil {
		return p.BeginTx(ctx, opts)
	}
	return nil, r.notOpen()
}

func (r poolRef) Acquire(ctx context.Context) (*pgxpool.Conn, error) {
	if p := r.get(); p != nil {
		return p.Acquire(ctx)
	}
	return nil, r.notOpen()
}

func (r poolRef) CopyFrom(ctx context.Context, table pgx.Identifier, cols []string, src pgx.CopyFromSource) (int64, error) {
	if p := r.get(); p != nil {
		return p.CopyFrom(ctx, table, cols, src)
	}
	return 0, r.notOpen()
}

func (r poolRef) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	if p := r.get(); p != nil {
		return p.SendBatch(ctx, b)
	}
	return failedBatch{r.notOpen()}
}

func (r poolRef) Ping(ctx context.Context) error {
	if p := r.get(); p != nil {
		return p.Ping(ctx)
	}
	return r.notOpen()
}

// Config answers, while the database isn't open, a configuration whose
// connections all fail with the not-open error: code that dials a
// connection of its own (the repository locks) fails the same way.
func (r poolRef) Config() *pgxpool.Config {
	if p := r.get(); p != nil {
		return p.Config()
	}
	cc, err := pgx.ParseConfig("postgres://localhost/mergepace")
	if err != nil {
		return &pgxpool.Config{ConnConfig: &pgx.ConnConfig{}}
	}
	notOpen := r.notOpen()
	cc.DialFunc = func(context.Context, string, string) (net.Conn, error) { return nil, notOpen }
	return &pgxpool.Config{ConnConfig: cc}
}

// Close closes the pool it owns; one it follows is left to its own DB.
func (r poolRef) Close() {
	if r.p != nil {
		r.p.Close()
	}
}

// failedRow is the row of a call made while the database isn't open.
type failedRow struct{ err error }

func (r failedRow) Scan(...any) error { return r.err }

// failedBatch is the result of a batch sent while the database isn't open.
type failedBatch struct{ err error }

func (b failedBatch) Exec() (pgconn.CommandTag, error) { return pgconn.CommandTag{}, b.err }
func (b failedBatch) Query() (pgx.Rows, error)         { return nil, b.err }
func (b failedBatch) QueryRow() pgx.Row                { return failedRow{b.err} }
func (b failedBatch) Close() error                     { return b.err }
func (b failedBatch) Tx() pgx.Tx                       { return nil }

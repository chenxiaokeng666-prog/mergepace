package store

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Green commit statuses left out only for who posted them (#5884, #5963):
// a merge decision's CI read notes them, and the Setup row that offers
// ci.trusted_statuses reads them, so a restart or another server copy
// starts from what was seen.

// droppedStatusesStage deletes the rows of an organization's repositories
// with its data ("Delete this organization's data"): they name accounts.
// Added after the stages already listed, so a deletion under way keeps its
// place in them.
var droppedStatusesStage = orgDeleteStage{table: "dropped_statuses", key: "repo"}

func init() { orgDeleteStages = append(orgDeleteStages, droppedStatusesStage) }

// MaxDroppedPerRepo bounds the dropped_statuses rows kept per repository:
// past it, the oldest are deleted.
const MaxDroppedPerRepo = 50

// maxDroppedName and maxDroppedLogin bound a saved status name and login,
// in bytes; a longer one isn't saved.
const (
	maxDroppedName  = 255
	maxDroppedLogin = 100
)

// DroppedStatus is a status name and the account whose green status of it
// was left out. AccountID is the code host's ID for the account (0 when
// it gave none), Login the account's login as shown. In a saved row, PR
// is the pull request it was last seen dropped on and Since when it was
// first saved.
type DroppedStatus struct {
	Name, Login string
	AccountID   int64
	PR          int
	Since       time.Time
}

// key is the account a pair is kept by: its ID where the code host gave
// one, else its login (any case).
func (d DroppedStatus) key() string {
	if d.AccountID > 0 {
		return "id:" + strconv.FormatInt(d.AccountID, 10)
	}
	return "login:" + strings.ToLower(d.Login)
}

func (d DroppedStatus) ok() bool {
	return d.Name != "" && len(d.Name) <= maxDroppedName && d.Login != "" && len(d.Login) <= maxDroppedLogin && d.AccountID >= 0
}

// DroppedRead is what one CI read of a pull request's head saw.
type DroppedRead struct {
	PR int
	// Dropped are the pairs whose green status was left out; Trusted the
	// pairs whose green status counted only for a ci.trusted_statuses
	// pair (each saved row of one is deleted).
	Dropped, Trusted []DroppedStatus
	// Complete: every status was read, so a row last seen on PR that
	// isn't in Dropped is no longer dropped there and is deleted.
	Complete bool
}

type droppedPair struct{ name, account string }

// NoteDroppedStatuses saves what read saw on repo (any case): each pair
// in Dropped is saved (a new one since now; one saved before keeps its
// time and moves to read.PR), each in Trusted is deleted, and, when the
// read was complete, so is every other row last seen on read.PR. Only
// the newest MaxDroppedPerRepo rows are kept. When nothing changes it
// only reads, so the same read again writes nothing.
func (db *DB) NoteDroppedStatuses(ctx context.Context, repo string, read DroppedRead, now time.Time) error {
	if repo == "" || read.PR <= 0 {
		return errors.New("store: a dropped status needs a repository and a pull request")
	}
	key := strings.ToLower(repo)
	saved, err := db.droppedRows(ctx, key)
	if err != nil {
		return err
	}
	dropped := map[droppedPair]DroppedStatus{}
	for _, d := range read.Dropped {
		if d.ok() {
			dropped[droppedPair{d.Name, d.key()}] = d
		}
	}
	gone := map[droppedPair]bool{}
	for _, t := range read.Trusted {
		if !t.ok() {
			continue
		}
		p := droppedPair{t.Name, t.key()}
		delete(dropped, p)
		if _, ok := saved[p]; ok {
			gone[p] = true
		}
	}
	if read.Complete {
		for p, r := range saved {
			if _, still := dropped[p]; !still && r.PR == read.PR {
				gone[p] = true
			}
		}
	}
	var put []DroppedStatus
	for p, d := range dropped {
		if r, ok := saved[p]; ok && r.PR == read.PR && r.Login == d.Login && r.AccountID == d.AccountID {
			continue
		}
		put = append(put, d)
	}
	if len(gone) == 0 && len(put) == 0 {
		return nil
	}
	sort.Slice(put, func(i, j int) bool { return put[i].Name+"\x00"+put[i].key() < put[j].Name+"\x00"+put[j].key() })
	return pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		for p := range gone {
			if _, err := tx.Exec(ctx, `DELETE FROM dropped_statuses WHERE repo = $1 AND name = $2 AND account = $3`, key, p.name, p.account); err != nil {
				return err
			}
		}
		for _, d := range put {
			// A row saved before keeps its time.
			if _, err := tx.Exec(ctx, `INSERT INTO dropped_statuses (repo, name, account, account_id, login, pr, since)
				VALUES ($1, $2, $3, $4, $5, $6, $7)
				ON CONFLICT (repo, name, account) DO UPDATE SET account_id = EXCLUDED.account_id, login = EXCLUDED.login, pr = EXCLUDED.pr`,
				key, d.Name, d.key(), d.AccountID, d.Login, read.PR, now.UTC()); err != nil {
				return err
			}
		}
		if len(put) == 0 {
			return nil
		}
		_, err := tx.Exec(ctx, `DELETE FROM dropped_statuses WHERE repo = $1 AND (name, account) NOT IN (
			SELECT name, account FROM dropped_statuses WHERE repo = $1 ORDER BY since DESC, name, account LIMIT $2)`, key, MaxDroppedPerRepo)
		return err
	})
}

// DroppedStatuses gives repo's (any case) saved pairs, newest first.
func (db *DB) DroppedStatuses(ctx context.Context, repo string) ([]DroppedStatus, error) {
	rows, err := db.pool.Query(ctx, `SELECT name, account_id, login, pr, since FROM dropped_statuses
		WHERE repo = $1 ORDER BY since DESC, name, account LIMIT $2`, strings.ToLower(repo), MaxDroppedPerRepo)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DroppedStatus
	for rows.Next() {
		var d DroppedStatus
		var pr int32
		if err := rows.Scan(&d.Name, &d.AccountID, &d.Login, &pr, &d.Since); err != nil {
			return nil, err
		}
		d.PR = int(pr)
		out = append(out, d)
	}
	return out, rows.Err()
}

// droppedRows reads repo's (lower case) saved rows, by pair.
func (db *DB) droppedRows(ctx context.Context, key string) (map[droppedPair]DroppedStatus, error) {
	rows, err := db.pool.Query(ctx, `SELECT name, account, account_id, login, pr, since FROM dropped_statuses WHERE repo = $1`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[droppedPair]DroppedStatus{}
	for rows.Next() {
		var d DroppedStatus
		var account string
		var pr int32
		if err := rows.Scan(&d.Name, &account, &d.AccountID, &d.Login, &pr, &d.Since); err != nil {
			return nil, err
		}
		d.PR = int(pr)
		out[droppedPair{d.Name, account}] = d
	}
	return out, rows.Err()
}

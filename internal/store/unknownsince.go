package store

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// MaxUnknownPerRepo bounds the unknown_since rows kept per repository:
// pull requests past it aren't saved, so they stay "not known yet".
const MaxUnknownPerRepo = 200

// UnknownPR is an open pull request whose review state isn't known at
// Head (#5925).
type UnknownPR struct {
	PR   int
	Head string
}

// NoteUnknown saves that the pull requests in unknown are not known now
// and answers since when each has been, by pull request: the saved time
// for one saved at the same head, now for one new or whose head changed.
// unknown is the whole list for repo: the rows of every other pull
// request (known now, closed, or left out of the list) are deleted, and
// only the first MaxUnknownPerRepo are saved. When nothing changes it
// only reads, so making the plan again writes nothing.
func (db *DB) NoteUnknown(ctx context.Context, repo string, unknown []UnknownPR, now time.Time) (map[int]time.Time, error) {
	if repo == "" {
		return nil, errors.New("store: an unknown pull request needs a repository")
	}
	key := strings.ToLower(repo)
	want := map[int]string{}
	var prs []int
	var heads []string
	for _, u := range unknown {
		if u.PR <= 0 || u.Head == "" {
			continue
		}
		if _, dup := want[u.PR]; dup {
			continue
		}
		if len(prs) == MaxUnknownPerRepo {
			break
		}
		want[u.PR] = u.Head
		prs = append(prs, u.PR)
		heads = append(heads, u.Head)
	}
	saved, err := db.unknownRows(ctx, db.pool, key)
	if err != nil {
		return nil, err
	}
	if sameUnknown(saved, want) {
		out := make(map[int]time.Time, len(saved))
		for pr, r := range saved {
			out[pr] = r.since
		}
		return out, nil
	}
	err = pgx.BeginFunc(ctx, db.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM unknown_since WHERE repo = $1 AND NOT (pr = ANY($2))`, key, int32s(prs)); err != nil {
			return err
		}
		if len(prs) == 0 {
			return nil
		}
		// Another copy's row at the same head keeps its older time; a
		// changed head starts again.
		_, err := tx.Exec(ctx, `INSERT INTO unknown_since (repo, pr, head, since)
			SELECT $1, u.pr, u.head, $4 FROM unnest($2::integer[], $3::text[]) AS u(pr, head)
			ON CONFLICT (repo, pr) DO UPDATE SET head = EXCLUDED.head, since = EXCLUDED.since
			WHERE unknown_since.head <> EXCLUDED.head`, key, int32s(prs), heads, now.UTC())
		if err != nil {
			return err
		}
		saved, err = db.unknownRows(ctx, tx, key)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make(map[int]time.Time, len(saved))
	for pr, r := range saved {
		if want[pr] == r.head {
			out[pr] = r.since
		}
	}
	return out, nil
}

// unknownRow is one saved row of unknown_since.
type unknownRow struct {
	head  string
	since time.Time
}

// unknownRows reads repo's (lower case) saved rows, by pull request.
func (db *DB) unknownRows(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, key string) (map[int]unknownRow, error) {
	rows, err := q.Query(ctx, `SELECT pr, head, since FROM unknown_since WHERE repo = $1`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]unknownRow{}
	for rows.Next() {
		var pr int32
		var r unknownRow
		if err := rows.Scan(&pr, &r.head, &r.since); err != nil {
			return nil, err
		}
		out[int(pr)] = r
	}
	return out, rows.Err()
}

// sameUnknown says the saved rows are exactly want: the same pull
// requests at the same heads.
func sameUnknown(saved map[int]unknownRow, want map[int]string) bool {
	if len(saved) != len(want) {
		return false
	}
	for pr, h := range want {
		if r, ok := saved[pr]; !ok || r.head != h {
			return false
		}
	}
	return true
}

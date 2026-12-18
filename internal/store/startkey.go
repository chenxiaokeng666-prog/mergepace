package store

import (
	"context"
	"strings"
)

// StartKeyState is how a reviewer start's run took its start (#2383): Bound
// when it asked start_info for it (BindStart), KeyGiven when start_info
// gave it an approval key (MarkStartKeyGiven), AskedAgain when it asked
// start_info again after that and got no key that time
// (MarkStartKeyAskedAgain, #3202).
type StartKeyState struct {
	Bound      bool
	KeyGiven   bool
	AskedAgain bool
}

// maxStartKeyStates caps StartKeyStates' IDs, as RecentStarts' answer is.
const maxStartKeyStates = maxRecentStarts

// MarkStartKeyGiven records that start_info is giving repo's start startID's
// run its approval key. It is recorded before the key is made, so a start
// whose key was made is always marked. It reports whether there was such a
// start.
func (db *DB) MarkStartKeyGiven(ctx context.Context, repo, startID string) (bool, error) {
	tag, err := db.pool.Exec(ctx, `UPDATE launcher_starts SET key_given = true
		WHERE lower(repo) = lower($1) AND id = $2`, repo, startID)
	return tag.RowsAffected() > 0, err
}

// MarkStartKeyAskedAgain records that repo's start startID's run asked
// start_info for its approval key again after it was given, and got none
// (#3202). It reports whether there was such a start.
func (db *DB) MarkStartKeyAskedAgain(ctx context.Context, repo, startID string) (bool, error) {
	tag, err := db.pool.Exec(ctx, `UPDATE launcher_starts SET key_asked_again = true
		WHERE lower(repo) = lower($1) AND id = $2`, repo, startID)
	return tag.RowsAffected() > 0, err
}

// StartKeyStates returns, for each of repo's starts in ids that exists, how
// its run took it, by start ID as saved. At most maxStartKeyStates IDs are
// read; the rest are left out.
func (db *DB) StartKeyStates(ctx context.Context, repo string, ids []string) (map[string]StartKeyState, error) {
	if len(ids) > maxStartKeyStates {
		ids = ids[:maxStartKeyStates]
	}
	want := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(id); id != "" {
			want = append(want, id)
		}
	}
	out := map[string]StartKeyState{}
	if len(want) == 0 {
		return out, nil
	}
	rows, err := db.pool.Query(ctx, `SELECT id, bound_to <> '', key_given, key_asked_again FROM launcher_starts
		WHERE lower(repo) = lower($1) AND id = ANY($2)`, repo, want)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var st StartKeyState
		if err := rows.Scan(&id, &st.Bound, &st.KeyGiven, &st.AskedAgain); err != nil {
			return nil, err
		}
		out[id] = st
	}
	return out, rows.Err()
}

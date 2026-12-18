package store

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mergepace/mergepace/internal/launcher"
	"github.com/mergepace/mergepace/internal/orglimits"
)

// orgUseQueries count, per lower-case organization, what each stored cap
// counts (orglimits.NearKinds), exactly as adding one does: $1 is the
// organizations to count (lower case), or NULL for every one; $2 is now,
// and $3 how recently a server copy must have been seen, for the queries
// that read them (args).
var orgUseQueries = []struct {
	kind orglimits.Kind
	args int // how many of $1, $2, $3 the query reads
	sql  string
}{
	// As TakeOnRepo's roomFor (orgReposCount): repositories holding a
	// place in each code account's organization, over all its code
	// accounts, or in the code account alone when it is linked to none.
	{orglimits.Repositories, 1, `WITH w AS (
			SELECT x.org, org_id_of_login(x.org) AS id FROM (
				SELECT unnest($1::text[]) AS org
				UNION SELECT DISTINCT org FROM org_repos WHERE $1::text[] IS NULL AND freed IS NULL
			) x
		)
		SELECT w.org, count(*) FROM w JOIN org_repos r ON r.freed IS NULL AND (r.org = w.org OR (w.id IS NOT NULL AND r.org_id = w.id))
		GROUP BY w.org`},
	// As orgKeysCount: worker and agent keys not cancelled nor expired, a
	// worker key once in each of its organizations.
	{orglimits.Keys, 2, `SELECT org, count(DISTINCT nonce) FROM (
			SELECT lower(split_part(repo, '/', 1)) AS org, nonce FROM agent_tokens
				WHERE kind IN ('', 'worker') AND cancelled IS NULL AND expires > $2
			UNION ALL
			SELECT lower(split_part(r, '/', 1)), nonce FROM agent_tokens, unnest(repos) AS r
				WHERE kind IN ('', 'worker') AND cancelled IS NULL AND expires > $2
		) k WHERE org <> '' AND ($1::text[] IS NULL OR org = ANY($1)) GROUP BY org`},
	// As checkOrgLaunchers: every launcher but the worker ones.
	{orglimits.Launchers, 1, `SELECT org, count(*) FROM (
			SELECT lower(split_part(repo, '/', 1)) AS org FROM launchers WHERE kind <> '` + launcher.KindWorker + `'
		) l WHERE org <> '' AND ($1::text[] IS NULL OR org = ANY($1)) GROUP BY org`},
	// As JoinWait: each key's slots once (its largest row) over the
	// organization's repositories, on copies seen lately ($3).
	{orglimits.WaitingSlots, 3, `SELECT org, sum(s)::bigint FROM (
			SELECT split_part(repo, '/', 1) AS org, max(slots) AS s FROM worker_waits
				WHERE until > $2 AND copy IN (SELECT copy FROM worker_copies WHERE seen > $3)
				GROUP BY 1, nonce
		) k WHERE org <> '' AND ($1::text[] IS NULL OR org = ANY($1)) GROUP BY org`},
}

// OrgUse counts what each organization in orgs (any case; nil for every
// organization with anything counted) holds of each stored cap
// (orglimits.NearKinds), as adding one counts it, in one round trip. The
// answer is keyed by lower-case organization; one holding nothing is left
// out. Calls a minute aren't counted here (orglimits.NearKinds).
func (db *DB) OrgUse(ctx context.Context, orgs []string, now time.Time) (map[string]orglimits.Counts, error) {
	var want []string // nil: every organization
	if orgs != nil {
		want = make([]string, 0, len(orgs))
		for _, o := range orgs {
			want = append(want, strings.ToLower(strings.TrimSpace(o)))
		}
	}
	b := &pgx.Batch{}
	for _, q := range orgUseQueries {
		b.Queue(q.sql, []any{want, now, now.Add(-CopySeenWithin)}[:q.args]...)
	}
	res := db.pool.SendBatch(ctx, b)
	defer res.Close()
	out := map[string]orglimits.Counts{}
	for _, q := range orgUseQueries {
		rows, err := res.Query()
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var org string
			var n int64
			if err := rows.Scan(&org, &n); err != nil {
				rows.Close()
				return nil, err
			}
			if out[org] == nil {
				out[org] = orglimits.Counts{}
			}
			out[org][q.kind] = int(n)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

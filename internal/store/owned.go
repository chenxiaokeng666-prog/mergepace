package store

// What a person owns (#1030, #5157; docs/design/trust, section 9, "A person
// leaving"): the launchers they added, the keys they made and the
// connections they added, in one read, so a page can list what to hand over
// or set up again before someone goes. Nothing in it is secret: a launcher
// comes with its secret left out, a key by its ID only (never the key) and a
// connection without its values. Mergepace knows nothing of schedules on a
// vendor's side, so none are listed.

import (
	"context"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/mergepace/mergepace/internal/launcher"
)

// MaxOwnedList caps each of OwnedBy's lists, so a person with thousands
// never makes one huge read. The totals say how many there are in all.
const MaxOwnedList = 200

// OwnedKey is an access key a person made that still works.
type OwnedKey struct {
	// ID is the key's ID, as the key list shows it: never the key itself.
	ID   string
	Repo string
	Name string
	Made time.Time
	// RepoOwned is a repository-owned key (made by an admin; it keeps
	// working after they lose admin access, until replaced).
	RepoOwned bool
}

// OwnedConnection is an integration connection a person added: where it is
// set and what it connects to, never its secrets.
type OwnedConnection struct {
	ID          string
	Level       string
	LevelID     string
	Integration string
	Repo        string
	Added       time.Time
}

// Owned is what OwnedBy found. Each list has at most MaxOwnedList entries
// and its total says how many there are in all.
type Owned struct {
	// Launchers are the person's, at every level, with each one's level,
	// repository, kind and roles, and their secrets left out.
	Launchers        []launcher.Launcher
	LaunchersTotal   int
	Keys             []OwnedKey
	KeysTotal        int
	Connections      []OwnedConnection
	ConnectionsTotal int
}

// OwnedBy lists what a owns. Launchers are the ones DeleteAccountLaunchers
// would delete (same loginIsTheirs: a launcher saved before IDs were kept
// counts by its login only when the code host says the login is theirs
// now); keys are those made by a's account ID that aren't cancelled or
// expired; connections are those added by a's account ID (a launcher's
// own secret isn't one).
func (db *DB) OwnedBy(ctx context.Context, a Account, loginIsTheirs bool) (Owned, error) {
	if !a.valid() {
		return Owned{}, errNoAccount
	}
	var out Owned
	var err error
	if out.Launchers, out.LaunchersTotal, err = ownedList(ctx, db, `launchers`, launcherColumns, accountLaunchersWhere,
		`level_kind, lower(repo), created, id`, scanLauncher, a.ID, a.Login, loginIsTheirs); err != nil {
		return Owned{}, err
	}
	for i := range out.Launchers {
		out.Launchers[i].Sealed = nil
	}
	if out.Keys, out.KeysTotal, err = ownedList(ctx, db, `agent_tokens`, `nonce, repo, name, issued, owned`,
		`maker_id = $1 AND cancelled IS NULL AND expires > now()`, `issued, nonce`, scanOwnedKey, a.ID); err != nil {
		return Owned{}, err
	}
	if out.Connections, out.ConnectionsTotal, err = ownedList(ctx, db, `connections`, `id, level, level_id, integration, repo, at`,
		`added_by_id = $1 AND launcher_id IS NULL`, `at, id`, scanOwnedConnection, a.ID); err != nil {
		return Owned{}, err
	}
	return out, nil
}

// ownedList reads at most MaxOwnedList rows of table where the condition
// holds, in the order given, and how many match in all (counted only when
// the list is full).
func ownedList[T any](ctx context.Context, db *DB, table, cols, where, order string, scan func(pgx.CollectableRow) (T, error), args ...any) ([]T, int, error) {
	rows, err := db.pool.Query(ctx, `SELECT `+cols+` FROM `+table+` WHERE `+where+` ORDER BY `+order+` LIMIT `+strconv.Itoa(MaxOwnedList), args...)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, scan)
	if err != nil {
		return nil, 0, err
	}
	total := len(list)
	if total == MaxOwnedList {
		if err := db.pool.QueryRow(ctx, `SELECT count(*) FROM `+table+` WHERE `+where, args...).Scan(&total); err != nil {
			return nil, 0, err
		}
	}
	return list, total, nil
}

func scanOwnedKey(row pgx.CollectableRow) (OwnedKey, error) {
	var k OwnedKey
	err := row.Scan(&k.ID, &k.Repo, &k.Name, &k.Made, &k.RepoOwned)
	return k, err
}

func scanOwnedConnection(row pgx.CollectableRow) (OwnedConnection, error) {
	var c OwnedConnection
	err := row.Scan(&c.ID, &c.Level, &c.LevelID, &c.Integration, &c.Repo, &c.Added)
	return c, err
}

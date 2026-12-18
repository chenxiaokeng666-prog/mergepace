-- The router's snapshot parts (#3698; internal/route, savedsnapshot.go):
-- each repository's default branch, open pull requests, pull requests of
-- the last 24 hours, CI queue and default branch runs, as last read from
-- the git host, with when each was read. A new server copy, or the same
-- one after a restart, starts from them: a part younger than the router's
-- cache time isn't read again. One row per repository (lower case) and
-- part. A webhook that changes a part drops it: data becomes NULL and
-- read_at the drop's time (plus a few seconds), and a save of a read made
-- at or before that is refused, so a copy that read the part just before
-- can't write it back. Rows older than the router's keep and past its cap
-- are deleted by the writer, and a repository's rows when the app is
-- removed from it.
CREATE TABLE IF NOT EXISTS router_snapshots (
	repo    text NOT NULL,
	part    text NOT NULL,
	read_at timestamptz NOT NULL,
	data    bytea,
	PRIMARY KEY (repo, part)
);
CREATE INDEX IF NOT EXISTS router_snapshots_read_at ON router_snapshots (read_at);

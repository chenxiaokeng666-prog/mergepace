-- The names a repository had before a rename or transfer (#4246):
-- RenameRepo saves each old name (lower case, owner/name) by the
-- repository's code host and ID, with the old name's owner. Its history
-- rows (claims, usage, stats, events) stay under the name they were saved
-- with, so deleting an organization's data keeps the rows under an old
-- name of a repository that lives in another organization now
-- (moved_repos), whether it moved before the deletion or during it. A name
-- another repository takes later is dropped here (RenameRepo), as its rows
-- can no longer be told apart. A repository renamed before this migration
-- has none (nothing saved says what it was called).
CREATE TABLE IF NOT EXISTS moved_old_names (
    host    text NOT NULL,
    repo_id text NOT NULL,
    name    text NOT NULL,
    owner   text NOT NULL,
    at      timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (host, repo_id, name)
);
CREATE INDEX IF NOT EXISTS moved_old_names_owner ON moved_old_names (owner);
CREATE INDEX IF NOT EXISTS moved_old_names_name ON moved_old_names (name);

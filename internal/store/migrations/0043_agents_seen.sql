-- The agent names seen in each repository (#157): each stable name (lower
-- case, without a start ID), when it was first and last seen, the login
-- behind its latest call ('' when none), how that call came in
-- ('connector', 'key' or 'start'), and who accepted it, when (NULL: not
-- accepted). repo is in lower case. Only the 200 names seen most lately
-- are kept per repository (agents.MaxPerRepo). A new table, so older
-- copies are unaffected.
CREATE TABLE IF NOT EXISTS agents_seen (
    repo        text NOT NULL,
    name        text NOT NULL,
    login       text NOT NULL DEFAULT '',
    via         text NOT NULL,
    first_seen  timestamptz NOT NULL,
    last_seen   timestamptz NOT NULL,
    accepted_by text NOT NULL DEFAULT '',
    accepted_at timestamptz,
    PRIMARY KEY (repo, name)
);
CREATE INDEX IF NOT EXISTS agents_seen_last ON agents_seen (repo, last_seen DESC);

-- Launchers: the ways Mergepace starts agents for a repository. Only the
-- sealed secret is kept (AES-GCM, key derived from MERGEPACE_TOKEN_KEY),
-- never the plain one.
CREATE TABLE IF NOT EXISTS launchers (
    id         text PRIMARY KEY,
    repo       text NOT NULL,
    kind       text NOT NULL,
    role       text NOT NULL,
    url        text NOT NULL,
    secret     bytea NOT NULL,          -- sealed
    paused     boolean NOT NULL DEFAULT false,
    broken     text NOT NULL DEFAULT '', -- why it's skipped; '' while it works
    created    timestamptz NOT NULL,
    created_by text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS launchers_repo ON launchers (lower(repo));

-- Every start of an agent, written before its request is sent. Kept 30
-- days.
CREATE TABLE IF NOT EXISTS launcher_starts (
    repo        text NOT NULL,
    id          text NOT NULL,           -- start ID, e.g. s-7f3c01a9b2
    launcher_id text NOT NULL,           -- no foreign key: starts outlive their launcher
    role        text NOT NULL,
    rule        text NOT NULL DEFAULT '',
    reason      text NOT NULL DEFAULT '',
    task        text NOT NULL DEFAULT '',
    pr          integer NOT NULL DEFAULT 0,
    head        text NOT NULL DEFAULT '',
    review_id   text NOT NULL DEFAULT '',
    at          timestamptz NOT NULL,
    called_in   timestamptz,             -- NULL until the run calls Mergepace
    result      text NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS launcher_starts_id ON launcher_starts (lower(repo), id);
CREATE INDEX IF NOT EXISTS launcher_starts_repo_at ON launcher_starts (lower(repo), at DESC);
CREATE INDEX IF NOT EXISTS launcher_starts_at ON launcher_starts (at);

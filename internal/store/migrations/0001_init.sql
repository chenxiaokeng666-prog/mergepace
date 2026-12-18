-- Claims agents hold. Rewritten as a whole on each save.
CREATE TABLE IF NOT EXISTS leases (
    id       text PRIMARY KEY,
    repo     text NOT NULL,
    agent    text NOT NULL,
    task     text NOT NULL,
    paths    jsonb NOT NULL DEFAULT '[]',
    granted  timestamptz NOT NULL,
    expires  timestamptz NOT NULL
);

-- Finished replays, so reports survive restarts and the home page can list
-- recent ones.
CREATE TABLE IF NOT EXISTS replays (
    id       text PRIMARY KEY,
    repo     text NOT NULL,
    days     integer NOT NULL,
    started  timestamptz NOT NULL,
    error    text NOT NULL DEFAULT '',
    report   jsonb,
    saved    timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS replays_repo_started ON replays (lower(repo), started DESC);

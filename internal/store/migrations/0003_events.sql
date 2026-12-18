-- What happened to work: claims, pull requests, CI results, merge decisions.
-- Appended at each save; older than 180 days is deleted.
CREATE TABLE IF NOT EXISTS events (
    id     bigserial PRIMARY KEY,
    at     timestamptz NOT NULL,
    repo   text NOT NULL,
    kind   text NOT NULL,
    agent  text NOT NULL DEFAULT '',
    task   text NOT NULL DEFAULT '',
    pr     integer NOT NULL DEFAULT 0,
    detail text NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS events_repo_at ON events (lower(repo), at DESC);
CREATE INDEX IF NOT EXISTS events_agent_at ON events (agent, at DESC) WHERE agent <> '';
CREATE INDEX IF NOT EXISTS events_at ON events (at);

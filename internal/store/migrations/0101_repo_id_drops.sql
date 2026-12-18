-- Repository names and IDs a webhook said to forget (#3163), so every
-- server copy forgets them, not only the one the webhook reached. Each
-- copy reads the new rows every few seconds. A row is the code host and
-- either a repository name or its ID (the other is ''): no person, no
-- secret. Rows older than about an hour (a kept ID's longest life) are
-- deleted by the copies.
CREATE TABLE IF NOT EXISTS repo_id_drops (
    seq bigserial PRIMARY KEY,
    host text NOT NULL,
    name text NOT NULL DEFAULT '',
    repo_id text NOT NULL DEFAULT '',
    at timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS repo_id_drops_host_at ON repo_id_drops (host, at);
CREATE INDEX IF NOT EXISTS repo_id_drops_at ON repo_id_drops (at);

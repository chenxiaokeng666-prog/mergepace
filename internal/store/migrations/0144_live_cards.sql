-- Each repository's Today cards as last read (#4704, #4693): one row per
-- repository (repo_key, lower case), replaced after each read. A new server
-- copy (every deploy) and every other copy answer the first Today visit
-- from it at once instead of reading the git host again while the person
-- waits. data is opaque here (the web package's encoding, which carries its
-- own shape so cards saved by other code are skipped); read_at is when the
-- cards were read, shown on the page. A save never replaces cards read
-- later. Rows not saved for 30 days are deleted.
CREATE TABLE IF NOT EXISTS live_cards (
    repo_key text PRIMARY KEY,
    data     bytea NOT NULL,
    read_at  timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS live_cards_read_at ON live_cards (read_at);

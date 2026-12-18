-- Each repository's kept list of pull requests for the Report, with their
-- changed files (#3452): one row per repository (repo_key, lower case),
-- replaced after each read. A new server copy (every deploy) loads it, so
-- its first Report read asks the git host only for what changed since,
-- instead of every pull request of the period and each one's files again.
-- data is the list as gzip-compressed JSON (replay.Cache.Export). Rows
-- unused for 30 days are deleted with the old replay jobs.
CREATE TABLE IF NOT EXISTS replay_lists (
    repo_key text PRIMARY KEY,
    data     bytea NOT NULL,
    saved    timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS replay_lists_saved ON replay_lists (saved);

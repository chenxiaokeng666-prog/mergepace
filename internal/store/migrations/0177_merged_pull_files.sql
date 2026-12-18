-- Each repository's merged pull requests and the files each changed
-- (#6195), so the co-change list behind suggested files (#6194) is built
-- from saved facts: no read of the code host for it and no timer. One row
-- per (repo_key, pull): the same merge seen twice (its webhook and
-- Mergepace's own merge, or two server copies) keeps one row. Only the
-- newest 200 merges per repository are kept; a save trims the rest.
CREATE TABLE IF NOT EXISTS merged_pull_files (
    repo_key  text        NOT NULL,
    pull      integer     NOT NULL,
    merged_at timestamptz NOT NULL,
    files     text[]      NOT NULL,
    PRIMARY KEY (repo_key, pull)
);
CREATE INDEX IF NOT EXISTS merged_pull_files_newest ON merged_pull_files (repo_key, merged_at DESC, pull DESC);

-- The pull requests a merge train left out (#5975; docs/design/launch,
-- "Merge train when the code host has no queue": "Building a train" and
-- "Red train"), at the exact head the train had, so a restart or another
-- server copy still starts the builder that fixes it:
--   check  the check that failed when it was tested alone ('' for a
--          conflict);
--   why    Mergepace's own words, e.g. "conflicts with #12 in the train"
--          or "failed in train: test".
-- One row per pull request (the newest leaving); a repository keeps its
-- newest 200, and rows older than a week are dropped on the next save.
CREATE TABLE IF NOT EXISTS merge_train_left (
    repo       text        NOT NULL, -- lower-case owner/name
    pr         integer     NOT NULL,
    head       text        NOT NULL,
    check_name text        NOT NULL DEFAULT '',
    why        text        NOT NULL DEFAULT '',
    left_at    timestamptz NOT NULL,
    PRIMARY KEY (repo, pr)
);
CREATE INDEX IF NOT EXISTS merge_train_left_at ON merge_train_left (repo, left_at DESC);

-- Pending hand-offs (#6256, part 2 of #6213): a builder pushed its work to
-- a branch but couldn't open the pull request, and gave its claim back
-- with that branch (release_claim's pushed_branch). While a row is kept
-- the task's files stay held for other tasks and the task is handed out
-- only as a continuation of the branch. One row per (repo, task), both in
-- lower case: a later hand-off of the same task replaces it. The row ends
-- when a pull request opens from the branch or the task's issue closes;
-- a save trims the oldest past a cap and rows older than the longest keep.
CREATE TABLE IF NOT EXISTS pending_handoffs (
    repo     text        NOT NULL,
    task     text        NOT NULL,
    branch   text        NOT NULL,
    why      text        NOT NULL DEFAULT '',
    agent    text        NOT NULL DEFAULT '',
    paths    text[]      NOT NULL DEFAULT '{}',
    saved_at timestamptz NOT NULL,
    PRIMARY KEY (repo, task)
);
CREATE INDEX IF NOT EXISTS pending_handoffs_newest ON pending_handoffs (repo, saved_at DESC);

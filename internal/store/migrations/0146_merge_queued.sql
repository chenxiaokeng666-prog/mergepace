-- The head Mergepace added to each pull request's merge queue (#4839), so
-- a restart or another server copy doesn't add it again, and a merge the
-- queue makes later counts as Mergepace's in the audit. One row per pull
-- request, for the last head added: a new add replaces it. A row goes when
-- the queue takes the pull request out, or when it merges or closes; a
-- repository keeps at most its newest 500 rows, and rows older than 30
-- days go when the repository's next add is saved.
CREATE TABLE IF NOT EXISTS merge_queued (
    repo      text        NOT NULL, -- lower-case owner/name
    pr        integer     NOT NULL,
    head      text        NOT NULL, -- the commit added to the queue
    queued_at timestamptz NOT NULL,
    PRIMARY KEY (repo, pr)
);
CREATE INDEX IF NOT EXISTS merge_queued_at ON merge_queued (repo, queued_at);

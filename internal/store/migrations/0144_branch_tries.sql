-- Mergepace's own tries to merge the base branch into a pull request's
-- branch (#3856, #4706): one row per pull request, for its last head tried.
-- A restart or another server copy reads them back, so a branch Mergepace
-- gave up on stays given up (a builder does it) and the first try's time,
-- which Stuck and the dispatcher date a branch that is still behind from,
-- is kept. A pull request's row goes when it merges or closes; a
-- repository keeps at most its newest 500 rows, and rows not saved for 30
-- days go when the repository's next try is saved.
CREATE TABLE IF NOT EXISTS branch_tries (
    repo     text        NOT NULL, -- lower-case owner/name
    pr       integer     NOT NULL,
    head     text        NOT NULL, -- the commit tried
    tries    integer     NOT NULL,
    next_at  timestamptz,          -- no try before this
    done     boolean     NOT NULL, -- refused or updated: no more tries
    gave_up  boolean     NOT NULL, -- refused, or every try failed
    first_at timestamptz NOT NULL, -- when this head was first tried
    saved_at timestamptz NOT NULL,
    PRIMARY KEY (repo, pr)
);
CREATE INDEX IF NOT EXISTS branch_tries_saved ON branch_tries (repo, saved_at);

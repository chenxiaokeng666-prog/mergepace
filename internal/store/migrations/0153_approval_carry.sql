-- Whether a pull request's new head carries an approved head's approval
-- (#5061): decided from the code host's facts (the new head only merges
-- the base branch in, and the pull request's own changes are the same) and
-- saved once per (repository, pull request, approved head, new head), so a
-- restart, a deploy or another server copy never reads that pair again
-- (AGENTS.md "Save, don't recompute"). repo is in lower case; base is the
-- base branch the facts were read against (a decision read against another
-- base never carries); reason says why in plain words. Rows older than an
-- approval is kept (approvals.Keep) are deleted with old approvals. The key
-- starts with repo, so "Delete this organization's data" finds an
-- organization's rows from it.
CREATE TABLE IF NOT EXISTS approval_carries (
    repo     text        NOT NULL,
    pr       integer     NOT NULL,
    approved text        NOT NULL,
    head     text        NOT NULL,
    base     text        NOT NULL,
    carries  boolean     NOT NULL,
    reason   text        NOT NULL,
    saved    timestamptz NOT NULL,
    PRIMARY KEY (repo, pr, approved, head)
);

CREATE INDEX IF NOT EXISTS approval_carries_saved ON approval_carries (saved);

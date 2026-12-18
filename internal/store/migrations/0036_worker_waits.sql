-- The open waits of waiting workers on every server copy (#921), so the
-- limits count across copies (one open wait per worker key, slots per
-- repository) and a copy deciding a start knows a worker waits somewhere.
-- One row per wait and repository (lower case). copy is the server copy
-- holding the wait (a random ID made at each start); open is false once
-- the wait ended and its free slots still count (lingering) until until.
-- Rows past until count for nothing and are deleted by the sweep, so a
-- copy that died leaves nothing behind for long.
CREATE TABLE IF NOT EXISTS worker_waits (
    nonce text NOT NULL,
    repo  text NOT NULL,
    copy  text NOT NULL,
    role  text NOT NULL,
    tiers text[] NOT NULL,
    slots integer NOT NULL,
    ready boolean NOT NULL,
    open  boolean NOT NULL,
    until timestamptz NOT NULL,
    PRIMARY KEY (nonce, repo)
);
CREATE INDEX IF NOT EXISTS worker_waits_repo ON worker_waits (repo, until);
CREATE INDEX IF NOT EXISTS worker_waits_until ON worker_waits (until);
CREATE INDEX IF NOT EXISTS worker_waits_copy ON worker_waits (copy);
-- When each server copy was last seen (SeeCopy, at each of its sweeps): a
-- copy's waits count only while it was seen lately, so the rows of a copy
-- that died without shutting down (out of memory, a lost machine) never
-- make its workers' keys look copied on another copy.
CREATE TABLE IF NOT EXISTS worker_copies (
    copy text PRIMARY KEY,
    seen timestamptz NOT NULL
);
-- The offered starts of the repositories a copy's workers wait for, read
-- when another copy says a start was offered there (OfferedStarts).
CREATE INDEX IF NOT EXISTS launcher_starts_offered ON launcher_starts (lower(repo), state_at) WHERE state = 'offered';

-- The Report read of each repository and period that every server copy
-- shares (#3062): one row per repository (repo_key, lower case) and
-- period, the latest read. The copy that claims a read writes its
-- progress, its numbers and its changed files here, and every copy shows
-- them, so a page polled across copies sees one read, not one per copy.
-- running is true while the read goes on (its numbers, then its changed
-- files); done is true once its numbers or error are there. heartbeat is
-- when the reading copy last wrote: a running row whose heartbeat is old
-- belongs to a copy that stopped, and another copy may take it over. rev
-- grows each time report changes, so a copy that has it already doesn't
-- read it again. Rows are replaced, never added per read: at most one per
-- repository and period (1 to 30 days); rows unused for 30 days are
-- deleted (store.DB.DeleteOldReplayJobs).
CREATE TABLE IF NOT EXISTS replay_jobs (
    repo_key  text NOT NULL,
    days      integer NOT NULL,
    id        text NOT NULL,
    repo      text NOT NULL,
    started   timestamptz NOT NULL,
    progress  text NOT NULL DEFAULT '',
    running   boolean NOT NULL,
    done      boolean NOT NULL DEFAULT false,
    error     text NOT NULL DEFAULT '',
    report    jsonb,
    rev       bigint NOT NULL DEFAULT 0,
    heartbeat timestamptz NOT NULL,
    ended     timestamptz,
    PRIMARY KEY (repo_key, days)
);

CREATE INDEX IF NOT EXISTS replay_jobs_heartbeat ON replay_jobs (heartbeat);

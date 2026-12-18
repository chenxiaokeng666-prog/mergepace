-- When each reason the dispatcher holds work back for started (#1457), so
-- "kept work waiting for more than 30 minutes" counts from the hold's
-- first start across restarts and server copies, and its notice comes once
-- per hold. One row per repository (lower case) and reason (a hash of the
-- reason's words); since is when the hold started, seen the last run that
-- saw it. A run deletes its repository's rows for holds that ended; rows no
-- run saw for a day (a repository no longer run) are deleted now and then.
CREATE TABLE IF NOT EXISTS dispatch_holds (
    repo   text NOT NULL,
    reason text NOT NULL,
    since  timestamptz NOT NULL,
    seen   timestamptz NOT NULL,
    PRIMARY KEY (repo, reason)
);
CREATE INDEX IF NOT EXISTS dispatch_holds_seen ON dispatch_holds (seen);

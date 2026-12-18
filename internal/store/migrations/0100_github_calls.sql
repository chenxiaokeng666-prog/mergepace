-- GitHub calls each server copy made, per installation, UTC hour and
-- caller (#3138), so the hour's counts survive restarts and add up across
-- copies. Each copy writes its own absolute numbers (an upsert), so a
-- retry never counts twice. The row with caller '' holds the copy's
-- answers from the cache and its calls in GitHub's current window
-- (window_reset, window_calls). It names no repository and no person:
-- the installation's account, a caller name and numbers. Rows older than
-- 48 hours are deleted by the writer.
CREATE TABLE IF NOT EXISTS github_calls (
    installation text NOT NULL,
    hour timestamptz NOT NULL,
    copy text NOT NULL,
    caller text NOT NULL,
    calls integer NOT NULL DEFAULT 0,
    from_cache integer NOT NULL DEFAULT 0,
    window_reset timestamptz,
    window_calls integer NOT NULL DEFAULT 0,
    saved timestamptz NOT NULL,
    PRIMARY KEY (installation, hour, copy, caller)
);

CREATE INDEX IF NOT EXISTS github_calls_hour ON github_calls (hour);
CREATE INDEX IF NOT EXISTS github_calls_window ON github_calls (installation, window_reset) WHERE caller = '';

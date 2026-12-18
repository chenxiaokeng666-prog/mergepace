-- The time each server copy had at least one request in flight, per UTC
-- hour (#4917), against the time it was up in that hour, so the hosting
-- docs' 7-day share ("time with a request in flight") survives restarts
-- and deploys and adds up across copies. Each copy writes its own
-- absolute numbers (an upsert), so a retry never counts twice: one row per
-- copy and hour, never one per request. Rows older than 8 days are
-- deleted by the writer. inflight_logged holds the UTC days whose daily
-- line a copy already logged, so one line is logged a day across copies
-- and restarts.
CREATE TABLE IF NOT EXISTS inflight_hours (
    copy text NOT NULL,
    hour timestamptz NOT NULL,
    busy_ms bigint NOT NULL DEFAULT 0,
    up_ms bigint NOT NULL DEFAULT 0,
    saved timestamptz NOT NULL,
    PRIMARY KEY (copy, hour)
);

CREATE INDEX IF NOT EXISTS inflight_hours_hour ON inflight_hours (hour);

CREATE TABLE IF NOT EXISTS inflight_logged (
    day date PRIMARY KEY
);

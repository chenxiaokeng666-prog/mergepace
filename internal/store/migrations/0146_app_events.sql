-- Which events the code host sends Mergepace's own install (#4791), e.g.
-- whether its check gets the merge queue's: read once for the whole
-- server and saved, so a restart or another server copy reads the answer
-- back instead of asking again. Read again only when the code host says
-- the install changed. One row per app; a read that fails drops the row,
-- so the answer reads as not known.
CREATE TABLE IF NOT EXISTS app_events (
    app_id   bigint      PRIMARY KEY,
    events   text[]      NOT NULL, -- the code host's event names, sorted
    settings text        NOT NULL, -- the page where the app's events are changed; '' none
    read_at  timestamptz NOT NULL
);

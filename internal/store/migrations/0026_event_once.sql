-- Events recorded once across restarts and server copies (#741): a
-- webhook redelivery of the same test run is recorded once, also when it
-- reaches another copy or comes after a restart. Each row is the key of one event already recorded; rows older
-- than KeepEventOnce are deleted.
CREATE TABLE IF NOT EXISTS event_once (
    repo text NOT NULL,
    key  text NOT NULL,
    at   timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS event_once_key ON event_once (lower(repo), key);
CREATE INDEX IF NOT EXISTS event_once_at ON event_once (at);

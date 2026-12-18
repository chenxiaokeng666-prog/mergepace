-- Webhook deliveries that changed state, remembered so the same signed
-- event and body sent again changes nothing (#1648). key is the SHA-256 of
-- the event header and the body; rows older than KeepWebhookSeen are
-- deleted in bounded batches.
CREATE TABLE IF NOT EXISTS webhook_seen (
    key text PRIMARY KEY,
    at  timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS webhook_seen_at ON webhook_seen (at);

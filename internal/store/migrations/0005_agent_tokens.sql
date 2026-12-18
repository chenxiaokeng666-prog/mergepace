-- Agent tokens made on the Connect an agent page, so one can be listed and
-- cancelled. Nothing secret: the token itself is never kept. Rows are
-- deleted once the token has expired.
CREATE TABLE IF NOT EXISTS agent_tokens (
    nonce        text PRIMARY KEY,
    repo         text NOT NULL,
    made_by      text NOT NULL DEFAULT '',
    issued       timestamptz NOT NULL,
    expires      timestamptz NOT NULL,
    cancelled    timestamptz,             -- NULL while the token works
    cancelled_by text NOT NULL DEFAULT ''
);

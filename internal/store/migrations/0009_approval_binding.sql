-- Approvals made through an agent token are bound to that token: its nonce
-- and its maker's GitHub account ID ("shared" and 0 for the shared
-- MERGEPACE_API_TOKEN). Connector sessions (login/agent) have neither.
-- Older rows have no binding: those whose agent has no "/" stop counting.
ALTER TABLE approvals ADD COLUMN IF NOT EXISTS token_nonce text NOT NULL DEFAULT '';
ALTER TABLE approvals ADD COLUMN IF NOT EXISTS maker_id bigint NOT NULL DEFAULT 0;

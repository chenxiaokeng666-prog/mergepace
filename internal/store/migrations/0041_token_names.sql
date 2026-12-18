-- Access keys get a name, a short ID to tell them apart on screen and a
-- last-used time (#274). shown is the first characters of the key's random
-- ID (nonce), never any of the key itself; keys made before keep it empty.
-- last_used is written at most once a minute per key.
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS name text NOT NULL DEFAULT 'Access key';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS shown text NOT NULL DEFAULT '';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS last_used timestamptz;

-- The ID (nonce) of the access key an agent's latest call with a key used
-- (#275), so the Agents page can say "Key cancelled" once that key is
-- cancelled: the key itself for an access key, a start key's worker key for
-- a run. Never the key itself. NULL: no call came with a key. A call
-- without one leaves it as it was. A new nullable column, so older copies
-- (which don't name it) are unaffected.
ALTER TABLE agents_seen ADD COLUMN IF NOT EXISTS key_id text;

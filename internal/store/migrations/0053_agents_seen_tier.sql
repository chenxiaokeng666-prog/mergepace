-- The task size (tier) an agent's access key last waited for work with
-- (#1585), so a machine's slot no launcher started shows its tier on every
-- server copy and after a restart, not only on the copy that saw the wait.
-- NULL: no wait with a tier was seen for the key. A new nullable column,
-- so older copies (which don't name it) are unaffected; it is bounded with
-- the agents seen.
ALTER TABLE agents_seen ADD COLUMN IF NOT EXISTS tier text;

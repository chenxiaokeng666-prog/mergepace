-- The access key a saved tier was saved for (#1619): the tier counts only
-- while it is the agent's current key_id, so a key change made by an older
-- copy (which leaves tier as it was) never shows the old key's tier. A new
-- nullable column, so older copies (which don't name it) are unaffected.
ALTER TABLE agents_seen ADD COLUMN IF NOT EXISTS tier_key text;

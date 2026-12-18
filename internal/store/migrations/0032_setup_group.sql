-- Setup groups (#654): keys approved together are one setup group, and the
-- self-review rule treats a group as one key. Empty: the key is a group of
-- its own (every key made before groups, and every key until one approval
-- can make several, #640). An approval keeps the group of the key it came
-- through, so the rule still holds after that key is gone.
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS setup_group text NOT NULL DEFAULT '';
ALTER TABLE approvals ADD COLUMN IF NOT EXISTS setup_group text NOT NULL DEFAULT '';

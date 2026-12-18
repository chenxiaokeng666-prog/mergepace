-- The base branch's head SHA known when an approval carry-over decision's
-- facts were read (#5110). A decision whose base head isn't the one known
-- now counts as unknown and is read again, so facts read before a forced
-- push to the base, but saved after the push forgot the others, never
-- count. Rows saved before this column have none ('') and count as
-- unknown.
ALTER TABLE approval_carries ADD COLUMN IF NOT EXISTS base_head text NOT NULL DEFAULT '';

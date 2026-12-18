-- Estimates kept up to date (docs/design/usage/README.md, "4. Estimate",
-- build step U10, #305).
--
-- usage_tasks gains each round's tier and the area and size of its claim's
-- paths, so the stats worker can group 90 days of samples without
-- rereading old events. Size '' means area and size aren't known (rows
-- written before this migration, or a claim whose paths weren't kept):
-- such rows count only in groups that need neither.
--
-- usage_estimates gains the group a row is for (grp: 1 same tier, area and
-- size; 2 same tier and area, size ''; 3 same tier, area and size '') and
-- the confidence the estimate was given, so an area named '' (paths at the
-- repository's top) never reads as "any area". The table is rewritten whole
-- by the stats worker and small, so its key is rebuilt here, in the
-- migration's transaction; usage_tasks only gains columns with constant
-- defaults, which rewrites nothing.
ALTER TABLE usage_tasks ADD COLUMN IF NOT EXISTS tier text NOT NULL DEFAULT '';
ALTER TABLE usage_tasks ADD COLUMN IF NOT EXISTS area text NOT NULL DEFAULT '';
ALTER TABLE usage_tasks ADD COLUMN IF NOT EXISTS size text NOT NULL DEFAULT '';

ALTER TABLE usage_estimates ADD COLUMN IF NOT EXISTS grp integer NOT NULL DEFAULT 0;
ALTER TABLE usage_estimates ADD COLUMN IF NOT EXISTS confidence text NOT NULL DEFAULT '';
DROP INDEX IF EXISTS usage_estimates_key;
CREATE UNIQUE INDEX IF NOT EXISTS usage_estimates_key ON usage_estimates (lower(repo), role, tier, grp, area, size);

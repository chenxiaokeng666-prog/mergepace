-- A person marking an agent's check "not run here" (#6308): someone who
-- may change the repository's setup turns a check an agent couldn't run
-- (reported failed by mistake: no Docker in its session, say) into
-- skipped on that head only, from the Rules page. The row keeps who did
-- it, when, why, and what the agent reported (was_passed; summary stays
-- the agent's own line). marked_at is null for a check nobody marked; an
-- agent reporting the check again on the same head clears the mark.
ALTER TABLE agent_checks ADD COLUMN IF NOT EXISTS marked_by text NOT NULL DEFAULT '';
ALTER TABLE agent_checks ADD COLUMN IF NOT EXISTS marked_at timestamptz;
ALTER TABLE agent_checks ADD COLUMN IF NOT EXISTS mark_reason text NOT NULL DEFAULT '';
ALTER TABLE agent_checks ADD COLUMN IF NOT EXISTS was_passed boolean NOT NULL DEFAULT false;

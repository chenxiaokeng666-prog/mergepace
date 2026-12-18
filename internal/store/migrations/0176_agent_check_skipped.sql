-- A check an agent reports as "not run here" (#6096: report_checks'
-- result skipped): it couldn't run in the agent's environment (no Docker,
-- no database), which is neither passed nor failed. Rows saved before keep
-- false: their result stays as reported.
ALTER TABLE agent_checks ADD COLUMN IF NOT EXISTS skipped boolean NOT NULL DEFAULT false;

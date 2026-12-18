-- The version of the rules for agents in force when a reviewer approved
-- (#353): recorded on the approval. Empty for rows
-- saved before this, and when no rules applied.
ALTER TABLE approvals ADD COLUMN IF NOT EXISTS rules_version text NOT NULL DEFAULT '';

-- The base branch a pull request merged into when a reviewer agent approved
-- it (#1631): the approval counts only while that is still the pull
-- request's base. Empty for approvals saved before this (and by older
-- server copies, which don't name the column): those count only on the
-- default branch, while the pull request's timeline shows no base change
-- after them.
ALTER TABLE approvals ADD COLUMN IF NOT EXISTS base text NOT NULL DEFAULT '';

-- Whether start_info gave a reviewer start's run its approval key (#2375,
-- #2383): a run that took its start through start_info (bound_to) but got
-- no key had no way to make its approvals count, so its refusal doesn't
-- keep its launcher from starting reviewers (web.ReviewersCantApprove).
-- false for every start made before; it has a default and no rewrite.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS key_given boolean NOT NULL DEFAULT false;

-- A reviewer's answers to the principles it checks, sent with its
-- approval through approve_pr (#3723; docs/design/projects, "Principles:
-- rules that are checked", "Reviewer checks"): a list of {id, result,
-- reason}, empty for approvals that sent none and for rows saved before
-- this. The reasons are outside text.
ALTER TABLE approvals ADD COLUMN IF NOT EXISTS principles jsonb NOT NULL DEFAULT '[]';

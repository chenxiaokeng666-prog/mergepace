-- Proposals of kind split (#4972): the planner proposes how to split a task
-- set aside after too many review rounds.
ALTER TABLE proposals DROP CONSTRAINT IF EXISTS proposals_kind_check;
ALTER TABLE proposals ADD CONSTRAINT proposals_kind_check
    CHECK (kind IN ('setting', 'instructions', 'issue', 'split'));

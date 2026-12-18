-- Tries at opening a pending hand-off's pull request (#6283, part 4 of
-- #6213): with handoff.open_pull_request on, Mergepace opens the pull
-- request from the saved branch itself. Each try is counted here, so a
-- restart or another server copy never tries more often or more times
-- than the rules say: tries, when the last one started, and its error in
-- plain words (never a secret). A later hand-off of the task starts again
-- from none.
ALTER TABLE pending_handoffs ADD COLUMN IF NOT EXISTS tries      integer     NOT NULL DEFAULT 0;
ALTER TABLE pending_handoffs ADD COLUMN IF NOT EXISTS tried_at   timestamptz;
ALTER TABLE pending_handoffs ADD COLUMN IF NOT EXISTS last_error text        NOT NULL DEFAULT '';

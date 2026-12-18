-- The pull request head each review round was asked on (#4701): reviews
-- asking for changes on one unchanged head count as one round, and a new
-- head after them as the next. Rounds saved before this ('') count one
-- each, as before.
ALTER TABLE task_rounds ADD COLUMN IF NOT EXISTS head text NOT NULL DEFAULT '';

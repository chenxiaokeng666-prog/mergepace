-- A new repository's Small preset waiting for its level (level_pending,
-- #2837) sets Agent starts a day and Reviewers at once with agents at the
-- same time (#4553): kept here too, so they reach the level with agents
-- rather than only the agents. 0 is "not waiting", as for a row saved
-- before these columns.
ALTER TABLE level_pending ADD COLUMN IF NOT EXISTS starts integer NOT NULL DEFAULT 0 CHECK (starts >= 0);
ALTER TABLE level_pending ADD COLUMN IF NOT EXISTS reviewers integer NOT NULL DEFAULT 0 CHECK (reviewers >= 0);

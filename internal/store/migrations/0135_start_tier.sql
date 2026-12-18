-- The tier of the work a start was made for (#4089): light, standard or
-- strong, saved with the start so it survives a restart and every server
-- copy reads the same. The dispatcher counts a builder still waiting for
-- its task only against free tasks of its own tier. '' for a start saved
-- before this: it counts against every tier (the strict side). Not the
-- offer's tier column (0024), which is the tier of worker an offered
-- start goes to.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS work_tier text NOT NULL DEFAULT '';

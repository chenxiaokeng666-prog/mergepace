-- What a start's request answered (docs/design/launch/README.md, "No
-- duplicates"): the run's ID when the platform gives one, and what
-- happened in plain words. Never a secret or a response body.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS run_id text NOT NULL DEFAULT '';
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS detail text NOT NULL DEFAULT '';

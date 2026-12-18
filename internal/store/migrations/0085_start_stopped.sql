-- "Stop this run" on the Agents page (#1020, trust design section 4): when
-- a person stopped a start's run, and who (their login, and their account
-- ID: 0 without sign-in). Every later call of that run, through the API or
-- the connector, is refused while it is set, on every server copy. NULL
-- for a start nobody stopped. Columns with defaults, so no rewrite.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS stopped timestamptz;
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS stopped_by text NOT NULL DEFAULT '';
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS stopped_by_id bigint NOT NULL DEFAULT 0;

-- Why start_info last refused a run asking for a start (#2447): taken,
-- closed (ended, or more than 3 hours old) or no_access (the run's
-- account has no write access to the repository); '' when it never
-- refused one. Only Mergepace's own answer sets it, never text a run
-- sent. A refused start still doesn't count as called in: a launcher
-- whose last 3 starts were all refused says so, with the fix, instead of
-- "never called Mergepace".
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS refused text NOT NULL DEFAULT '';

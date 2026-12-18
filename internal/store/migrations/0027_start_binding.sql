-- Who asked for a start (#662, docs/design/launch, "Mergepace runs the
-- team", part 1): start_info answers once per start, to the first caller
-- (its connector account or its key), so a second run can't take the same
-- start. '' until someone asks.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS bound_to text NOT NULL DEFAULT '';
-- start_info may be called with the start ID alone: find it by its ID.
CREATE INDEX IF NOT EXISTS launcher_starts_by_id ON launcher_starts (id);

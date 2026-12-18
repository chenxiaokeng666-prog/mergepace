-- When a launcher that answered 429 to a start may start again (#5014):
-- its Retry-After, saved with the start, so a restart or another server
-- copy waits only that long rather than the full hour. NULL: not said,
-- or saved before this column; such a start waits the full hour.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS retry_until timestamptz;

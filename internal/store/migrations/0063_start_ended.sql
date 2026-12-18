-- When a started run sent its final usage report (#1939): its run ended,
-- so the start stops counting as running at once (dispatch.StartRunning),
-- on every server copy, instead of CallInWindow after its last call. NULL
-- while that isn't known; the start then counts as before.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS ended timestamptz;

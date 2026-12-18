-- Whether the code host refused Mergepace's last re-run of main's failed
-- jobs as not allowed (#4307; ci.rerun_failed_on_main without the
-- permission to re-run), kept with the Setup result like the status issue's
-- refusal (0039_setup_noted.sql), so every server copy and a restart show
-- Setup's row: rerun_refused is true when it was refused, false when the
-- last re-run was accepted; rerun_at is when. NULL: never noted. The number
-- is shared with 0139_grants.sql (names, not numbers, mark what ran). Only
-- adds columns, so older copies keep working while newer ones start.
ALTER TABLE setup_results ADD COLUMN IF NOT EXISTS rerun_refused boolean;
ALTER TABLE setup_results ADD COLUMN IF NOT EXISTS rerun_at timestamptz;

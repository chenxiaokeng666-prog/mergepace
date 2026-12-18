-- What Mergepace notes itself about a repository when it happens (#1297),
-- kept with its Setup result so every server copy and a restart read the
-- same: how its last post of its check went (posted: true, or false when
-- the code host refused it), why the last write of the status issue was
-- refused ('' when it worked) and when the first run was first seen done.
-- Each fact has its own time; NULL: never noted ("not read"). A posted_at
-- with a NULL posted reads as not read too (nothing writes one today).
-- Only adds columns, so older copies keep working while newer ones start.
-- One thing shows during the upgrade: a newer copy saving only notes for a
-- repository with no row yet adds one with no rows and checked at the zero
-- time, which a newer copy reads as "not checked yet" but an older copy
-- takes for a check with no rows, so its Setup page for that repository
-- is empty until a check's result is saved (by any copy that runs checks)
-- or someone presses "Check again", or until the older copy stops.
ALTER TABLE setup_results ADD COLUMN IF NOT EXISTS posted boolean;
ALTER TABLE setup_results ADD COLUMN IF NOT EXISTS posted_at timestamptz;
ALTER TABLE setup_results ADD COLUMN IF NOT EXISTS issue_refused text;
ALTER TABLE setup_results ADD COLUMN IF NOT EXISTS issue_at timestamptz;
ALTER TABLE setup_results ADD COLUMN IF NOT EXISTS first_run_done timestamptz;

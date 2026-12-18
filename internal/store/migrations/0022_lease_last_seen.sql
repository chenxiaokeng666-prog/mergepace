-- The last news from each claim's agent (#78): any call it made. A claim
-- ends the repository's claim length after it, and a restart keeps it.
-- Rows saved before this have none (NULL): a restore counts as news for
-- them, as before.
ALTER TABLE leases ADD COLUMN IF NOT EXISTS last_seen timestamptz;

-- Any page's last data per repository and page (#6046, #6052), not only
-- Today's cards: live_cards becomes page_snaps, one row per (repo_key,
-- page). Today's saved rows stay and are read as page 'today', so the
-- first visit after this deploy still answers from them. A new server copy
-- (every deploy) and every other copy answer a page's first visit from its
-- row at once instead of reading the git host again while the person
-- waits. data is opaque here (the web package's encoding, which carries its
-- own shape so data saved by other code is skipped); read_at is when the
-- data was read, shown on the page. A save never replaces data read later.
-- Rows not saved for 30 days are deleted.
ALTER TABLE live_cards RENAME TO page_snaps;
ALTER TABLE page_snaps ADD COLUMN IF NOT EXISTS page text NOT NULL DEFAULT 'today';
ALTER TABLE page_snaps ALTER COLUMN page DROP DEFAULT;
ALTER TABLE page_snaps DROP CONSTRAINT IF EXISTS live_cards_pkey;
ALTER TABLE page_snaps ADD PRIMARY KEY (repo_key, page);
ALTER INDEX IF EXISTS live_cards_read_at RENAME TO page_snaps_read_at;

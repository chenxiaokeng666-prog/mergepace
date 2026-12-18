-- When the app was removed from a repository (#1850): store.DB.DropRepos
-- keeps its row, with dropped and freed both set, instead of deleting it,
-- so every server copy can tell a dropped repository from one never
-- recorded (a redelivered removal needn't be confirmed with the code host
-- again). A dropped row counts as no row: it holds no place, and isn't a
-- known organization for the new organizations a day. Adding the app back
-- deletes the row (store.DB.UndropRepos); taking the repository on again
-- clears dropped. A copy older than this migration reads such a row as
-- freed by "Stop using Mergepace": it holds no place there either.
-- Rows dropped more than a week ago are deleted (store.DB.DropRepos).
ALTER TABLE org_repos ADD COLUMN IF NOT EXISTS dropped timestamptz;
CREATE INDEX IF NOT EXISTS org_repos_dropped ON org_repos (dropped) WHERE dropped IS NOT NULL;

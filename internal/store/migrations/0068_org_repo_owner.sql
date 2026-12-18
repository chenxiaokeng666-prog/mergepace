-- The owner's account ID of each repository taken on (#2052), so "Delete
-- this organization's data" can tell the real owner from whoever takes a
-- renamed owner's old login. Recorded when a delivery from the code host
-- names it (store.DB.TakeOnRepoOwned, store.DB.NoteRepoOwners) and never
-- changed after; NULL for rows taken before this change (no backfill).
-- No default, so adding it is quick.
ALTER TABLE org_repos ADD COLUMN IF NOT EXISTS owner_id bigint;
-- One organization's rows, freed and dropped ones too (store.DB.OwnerIDOf).
CREATE INDEX IF NOT EXISTS org_repos_org_all ON org_repos (org);

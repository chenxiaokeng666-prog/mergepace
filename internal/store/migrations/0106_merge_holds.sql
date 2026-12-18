-- Merge holds after a dropped webhook delivery (#3378): when a server copy
-- drops a signed delivery for a repository as busy, its pr_merged event
-- may never come, so merges there are held at the cap for an hour
-- (web.deliveryHold). Saved here, every server copy and a restart see the
-- same holds. One row per repository (repo_key, lower case), or '*' when
-- every repository is held; held_at is when the newest drop happened.
-- Rows older than the hold are deleted when a new one is saved
-- (store.DB.NoteMergeHold), and at most store.MaxMergeHolds are kept.
CREATE TABLE IF NOT EXISTS merge_holds (
    repo_key text PRIMARY KEY,
    held_at  timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS merge_holds_held_at ON merge_holds (held_at);

-- Who added each launcher, by account ID (#1929): "Delete my account"
-- finds a person's launchers by it, so a login that was renamed and taken
-- by someone else neither deletes the other person's launchers nor misses
-- the person's own. 0 for launchers saved before, and for those no person
-- added (the server-wide access key, a waiting worker).
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS created_by_id bigint NOT NULL DEFAULT 0;
CREATE INDEX IF NOT EXISTS launchers_created_by_id ON launchers (created_by_id) WHERE created_by_id <> 0;

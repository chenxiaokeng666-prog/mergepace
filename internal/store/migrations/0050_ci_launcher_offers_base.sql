-- "Add agents › CI" offers (#1477): base_sha is the SHA-256 (hex) of the
-- launcher's workflow file already on the default branch when the offer
-- was made ('' when there was none, or it couldn't be read). While the
-- default branch still has that very file, the offer waits for the new
-- one to merge instead of failing at once. A new column with a default,
-- so older copies (which don't name it) are unaffected.
ALTER TABLE ci_launcher_offers ADD COLUMN IF NOT EXISTS base_sha text NOT NULL DEFAULT '';

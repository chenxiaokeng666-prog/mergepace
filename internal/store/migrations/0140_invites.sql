-- Invite links (#4362, part 4b of #981; docs/design/access/README.md,
-- "Invite links" and "Data"): one role at one organization or project,
-- given to the first signed-in person who accepts the link.
--   * level is org or project; level_id is the level's key (as in grants);
--   * role is viewer, member or admin: never owner (Owner is given to a
--     named login or group only);
--   * token_hash is the SHA-256 of the link's token, in lowercase hex: the
--     token itself is shown once, to whoever made it, and never kept;
--   * by and by_login are who made it (store.Who), at created; it stops
--     working at expires (7 days later);
--   * used_by is the account ID (as text) that accepted it, at used_at;
--     withdrawn_at is when an Admin or Owner withdrew it.
-- Open means unused, not withdrawn and not expired. At most 20 open per
-- level (checked when one is made, under the level's lock).
CREATE TABLE IF NOT EXISTS invites (
	id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	level        text NOT NULL CHECK (level IN ('org', 'project')),
	level_id     text NOT NULL,
	role         text NOT NULL CHECK (role IN ('viewer', 'member', 'admin')),
	token_hash   text NOT NULL UNIQUE,
	by           text NOT NULL,
	by_login     text NOT NULL DEFAULT '',
	created      timestamptz NOT NULL,
	expires      timestamptz NOT NULL,
	used_by      text,
	used_at      timestamptz,
	withdrawn_at timestamptz,
	CHECK ((used_by IS NULL) = (used_at IS NULL)),
	CHECK (used_at IS NULL OR withdrawn_at IS NULL)
);
-- A level's invites, open ones first to count and list.
CREATE INDEX IF NOT EXISTS invites_level ON invites (level, level_id, expires);

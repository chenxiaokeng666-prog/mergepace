-- Grants (#4361, part 4a of #981; docs/design/access/README.md, "Roles"
-- and "Data"): a role given at an organization or a project to a person's
-- account or (from access step 5, #982) to a group of the organization's
-- own sign-in provider. Nothing reads them yet.
--   * level is org or project; level_id is the level's key (store.OrgKey,
--     or the project's ID);
--   * grantee_kind is account or group. For an account, grantee is the
--     Mergepace account ID and code_host and code_host_user_id are the
--     code host account it was granted to, resolved when it was made (its
--     stable ID, never a login, so a rename doesn't move it). For a group,
--     grantee is the group's ID at provider_config (and tenant, when the
--     provider has them);
--   * role is viewer, member, admin or owner: a name, never a number;
--   * by and by_login are who made or last changed it (store.Who), at when.
-- One per grantee and level: a new role replaces the old one. At most 200
-- per level (checked on insert, under the level's lock).
CREATE TABLE IF NOT EXISTS grants (
	level             text NOT NULL CHECK (level IN ('org', 'project')),
	level_id          text NOT NULL,
	grantee_kind      text NOT NULL CHECK (grantee_kind IN ('account', 'group')),
	grantee           text NOT NULL,
	code_host         text NOT NULL DEFAULT '',
	code_host_user_id text NOT NULL DEFAULT '',
	provider_config   text NOT NULL DEFAULT '',
	tenant            text NOT NULL DEFAULT '',
	role              text NOT NULL CHECK (role IN ('viewer', 'member', 'admin', 'owner')),
	by                text NOT NULL,
	by_login          text NOT NULL DEFAULT '',
	at                timestamptz NOT NULL,
	PRIMARY KEY (level, level_id, grantee_kind, grantee),
	CHECK (grantee_kind <> 'account' OR (code_host <> '' AND code_host_user_id <> ''))
);
-- An account's grants on the levels above a repository, in one query.
CREATE INDEX IF NOT EXISTS grants_grantee ON grants (grantee_kind, grantee);

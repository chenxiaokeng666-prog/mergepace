-- The account ID of the connector session whose call was a start's first
-- call-in (#796), next to its login (mcp_login, 0017): a start's usage
-- belongs to that account even after its login is renamed, and not to
-- whoever takes the old login. 0 for starts saved before, which keep
-- comparing by login.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS mcp_id bigint NOT NULL DEFAULT 0;

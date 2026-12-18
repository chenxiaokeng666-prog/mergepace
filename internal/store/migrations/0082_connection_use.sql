-- Connections in use, revoked, and their read and write log (#980;
-- docs/design/access/README.md, "Connections" and "Data"):
--   * first_used is when a call made for the connection through the
--     shared client first worked (tests by a person don't count): from
--     then on it is in use, and changing it needs a code host role;
--     last_used and last_used_by say when and by what (the caller, never
--     a secret) it was last used;
--   * revoked_at and revoked_by say when and by whom "Revoke the secret"
--     last removed its secrets; revoked_in_use is set when it was in use
--     then, so a new secret also needs a code host role.
-- may_serve (0075) now holds the repositories (owner/name) that may
-- receive what the connection reads.
ALTER TABLE connections ADD COLUMN IF NOT EXISTS first_used timestamptz;
ALTER TABLE connections ADD COLUMN IF NOT EXISTS last_used timestamptz;
ALTER TABLE connections ADD COLUMN IF NOT EXISTS last_used_by text NOT NULL DEFAULT '';
ALTER TABLE connections ADD COLUMN IF NOT EXISTS revoked_at timestamptz;
ALTER TABLE connections ADD COLUMN IF NOT EXISTS revoked_by text NOT NULL DEFAULT '';
ALTER TABLE connections ADD COLUMN IF NOT EXISTS revoked_in_use boolean NOT NULL DEFAULT false;

-- The read and write log: one row per call checked against a connection's
-- scope, refused ones included. No address path or query, header, body or
-- secret: the host, what the call reached in the scope, the repository it
-- was for, and how it ended. org is the connection's organization in
-- lower case. Kept 90 days, at most 100,000 rows per organization (oldest
-- first out), pruned as rows are added (AddConnectionUse). Rows stay when
-- their connection is removed (they are its history) and go with their
-- organization's data.
CREATE TABLE IF NOT EXISTS connection_log (
	id            bigserial PRIMARY KEY,
	org           text NOT NULL,
	connection_id text NOT NULL,
	repo          text NOT NULL DEFAULT '',
	integration   text NOT NULL,
	at            timestamptz NOT NULL,
	caller        text NOT NULL DEFAULT '',
	by_login      text NOT NULL DEFAULT '',
	method        text NOT NULL,
	write         boolean NOT NULL,
	target        text NOT NULL DEFAULT '',
	reach_key     text NOT NULL DEFAULT '',
	reach_entry   text NOT NULL DEFAULT '',
	for_repo      text NOT NULL DEFAULT '',
	outcome       text NOT NULL,
	status        integer NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS connection_log_org ON connection_log (org, id);
CREATE INDEX IF NOT EXISTS connection_log_connection ON connection_log (connection_id, id);
CREATE INDEX IF NOT EXISTS connection_log_by ON connection_log (lower(by_login)) WHERE by_login <> '';
CREATE INDEX IF NOT EXISTS connection_log_org_at ON connection_log (org, at);
-- How many rows each organization has in connection_log, kept in the same
-- transaction as each add and prune, so the cap is checked without
-- counting (and two adds at once for one organization take turns on its
-- row, not on a global lock).
CREATE TABLE IF NOT EXISTS connection_log_counts (
	org text PRIMARY KEY,
	n   bigint NOT NULL DEFAULT 0
);

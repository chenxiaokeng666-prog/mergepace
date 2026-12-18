-- Connections (#346; docs/design/access/README.md, "Connections" and
-- "Data"): one row per level and integration a level connected to (task
-- sources, notifiers and later ones; launchers keep their own table for
-- now). Keyed by level so a move to another level is a copy:
--   * level is server, org, project or repo; level_id is the level's key
--     (a repository's code host and stable ID, store.RepoKey, or its name
--     in lower case on a server that reads no IDs);
--   * options and scope are what the integration's Spec declares, checked
--     on save; audience is who may use it (admins of its own level);
--     may_serve stays empty until access step 3;
--   * sealed_secret holds all of the connection's secrets, sealed together
--     with secret.Sealer and bound to id: never the plain ones.
--     secrets_set says which are set, when and by whom (no values).
--   * added_by_id is the code host account ID of the person who added it:
--     deleting that account removes the connection and its secrets.
-- At most 50 per level (checked on insert, under the level's lock).
CREATE TABLE IF NOT EXISTS connections (
	id            text PRIMARY KEY,
	level         text NOT NULL,
	level_id      text NOT NULL,
	integration   text NOT NULL,
	repo          text NOT NULL DEFAULT '',
	options       jsonb NOT NULL DEFAULT '{}',
	scope         jsonb NOT NULL DEFAULT '{}',
	audience      text NOT NULL DEFAULT 'admins',
	may_serve     text[] NOT NULL DEFAULT '{}',
	sealed_secret bytea,
	secrets_set   jsonb NOT NULL DEFAULT '{}',
	added_by      text NOT NULL,
	added_by_id   bigint NOT NULL DEFAULT 0,
	at            timestamptz NOT NULL,
	changed_by    text NOT NULL DEFAULT '',
	changed       timestamptz NOT NULL,
	UNIQUE (level_id, level, integration)
);
CREATE INDEX IF NOT EXISTS connections_added_by_id ON connections (added_by_id) WHERE added_by_id <> 0;

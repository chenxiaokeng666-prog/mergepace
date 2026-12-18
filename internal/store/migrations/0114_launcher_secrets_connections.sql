-- Launchers keep their secrets in the credential store (#3590; access
-- design, "Connections": launchers, task sources and notifiers keep
-- secrets one way). Each launcher's sealed secret is the secret of one
-- connection bound to that launcher:
--   * id and level_id are the launcher's ID and level is 'launcher', so
--     the sealed bytes stay bound to the ID they were sealed for (the
--     re-seal of connections opens them with the row's ID) and never show
--     among a level's own integrations or count toward its 50;
--   * launcher_id ties the row to its launcher: deleting a launcher, by
--     any path (removing it, a person's account, a project, an
--     organization's data), deletes its secret with it.
-- launchers.secret is no longer read: the move copies the sealed bytes as
-- they are (nothing is opened or sealed again) and clears the old value in
-- the same statement. Run again, it finds nothing to move. A row that
-- can't be moved (bytes that aren't a sealed secret, or a connection with
-- that ID holding other bytes) keeps its old value; the server lists it in
-- its log by launcher ID at start (store.DB.MoveLauncherSecrets).
ALTER TABLE connections ADD COLUMN IF NOT EXISTS launcher_id text REFERENCES launchers (id) ON DELETE CASCADE;
CREATE UNIQUE INDEX IF NOT EXISTS connections_launcher ON connections (launcher_id) WHERE launcher_id IS NOT NULL;
ALTER TABLE launchers ALTER COLUMN secret DROP NOT NULL;

WITH moved AS (
	INSERT INTO connections (id, level, level_id, integration, repo, audience, sealed_secret, secrets_set, added_by, added_by_id, at, changed_by, changed, launcher_id)
	SELECT l.id, 'launcher', l.id, 'launcher', '', 'admins', l.secret,
		jsonb_build_object('secret', jsonb_build_object('at', l.created, 'by', l.created_by)),
		l.created_by, 0, l.created, '', now(), l.id
	FROM launchers l
	WHERE l.secret IS NOT NULL AND length(l.secret) > 1 AND substring(l.secret from 1 for 1) IN ('\x01'::bytea, '\x02'::bytea)
	ON CONFLICT DO NOTHING
	RETURNING launcher_id
)
UPDATE launchers SET secret = NULL WHERE id IN (SELECT launcher_id FROM moved);

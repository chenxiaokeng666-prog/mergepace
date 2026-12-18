-- Launchers at a level (#220; projects design, "Launchers at a level"): a
-- launcher is set at a repository, a project or an organization. Every
-- launcher saved before is a repository's. level_key names the level: the
-- repository's code host and ID (host:repo_id, '' while its ID isn't
-- known yet), the project's ID, or the organization's code host and owner
-- ID (host:owner_id). A launcher at an organization or a project keeps the
-- organization's login in repo (no '/'), so it is counted, sealed and
-- deleted with its organization as a repository's launcher is.
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS level_kind text NOT NULL DEFAULT 'repo';
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS level_key text NOT NULL DEFAULT '';
UPDATE launchers SET level_key = host || ':' || repo_id
	WHERE level_kind = 'repo' AND level_key = '' AND host <> '' AND repo_id NOT IN ('', '-');
CREATE INDEX IF NOT EXISTS launchers_level ON launchers (level_kind, level_key) WHERE level_kind <> 'repo';
-- A repository's organization is found by its owner's login on each
-- dispatcher run (store.DB.LaunchersInForce).
CREATE INDEX IF NOT EXISTS orgs_login ON orgs (lower(owner_login));

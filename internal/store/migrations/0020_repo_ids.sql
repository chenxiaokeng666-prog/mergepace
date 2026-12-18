-- Repositories by their code host's stable ID, not only their name (#389):
-- a name can be freed (an account renamed or deleted) and taken by another
-- repository, which must not get the old one's settings, launchers or
-- agent tokens. host is the code host ("github.com"), repo_id the
-- repository's ID there, as text like the levels tables (0012). Both are
-- '' on rows saved before this, until FillRepoIDs reads them from the code
-- host; such rows aren't used meanwhile. Rows whose name the code host
-- didn't have get repo_id '-' (gone): looked up once, never filled in
-- later and used for no repository. repo stays, as the name people
-- see, and follows a rename (RenameRepo).
ALTER TABLE repo_settings ADD COLUMN IF NOT EXISTS host text NOT NULL DEFAULT '';
ALTER TABLE repo_settings ADD COLUMN IF NOT EXISTS repo_id text NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS repo_settings_repo_id ON repo_settings (host, repo_id) WHERE repo_id NOT IN ('', '-');

ALTER TABLE launchers ADD COLUMN IF NOT EXISTS host text NOT NULL DEFAULT '';
ALTER TABLE launchers ADD COLUMN IF NOT EXISTS repo_id text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS launchers_repo_id ON launchers (host, repo_id) WHERE repo_id <> '';

-- An access or start key's repository ID is repo_id; a worker key's are
-- repo_ids, one for each of repos ('' where not known yet).
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS host text NOT NULL DEFAULT '';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS repo_id text NOT NULL DEFAULT '';
ALTER TABLE agent_tokens ADD COLUMN IF NOT EXISTS repo_ids text[] NOT NULL DEFAULT '{}';

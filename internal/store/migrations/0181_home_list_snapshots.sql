-- Each person's last list of repositories (#6276), so a new sign-in, a
-- deploy or another server copy draws All repositories and every page's
-- menu from it at once ("updated 3 minutes ago") while the list is read
-- again from the git host behind it. account_key names whose list it is
-- (the web package's key: "u" and the GitHub account ID, or "app" for the
-- one list of every installed repository). It is never used to decide
-- access: opening a repository and every save check that themselves. A
-- save never replaces a list read later. Lists not read for RepoListsKeep
-- are deleted, and signing out deletes the person's.
CREATE TABLE IF NOT EXISTS home_lists (
	account_key text PRIMARY KEY,
	repos text[] NOT NULL,
	read_at timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS home_lists_read_at ON home_lists (read_at);

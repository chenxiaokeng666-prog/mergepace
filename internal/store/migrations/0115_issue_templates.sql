-- What Mergepace read of each repository's issue templates (#1753): the
-- labels each template in .github/ISSUE_TEMPLATE adds, for the Setup row
-- that warns when one adds the task, urgent or question label. Read only on
-- a push to the default branch that changes that folder, and once when the
-- repository is first seen, so a restart or another server copy asks the
-- code host nothing again. One row per repository: commit_sha is the commit it
-- was read at, seen_at when that commit was pushed (or the read started,
-- for a first read), so an older read never replaces a newer one. Only the
-- templates' names, files and labels are kept, never their text.
CREATE TABLE IF NOT EXISTS issue_templates (
	repo      text NOT NULL,
	branch    text NOT NULL DEFAULT '',
	commit_sha text NOT NULL DEFAULT '',
	templates jsonb NOT NULL DEFAULT '[]',
	seen_at   timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS issue_templates_repo ON issue_templates (lower(repo));

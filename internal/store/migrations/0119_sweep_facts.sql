-- What the merge-check sweep knows (#3697; internal/web, check.go): each
-- repository's pace (its last event, agent call or page visit, when the
-- sweep last listed it, and whether agent pull requests were open then),
-- and each open pull request's last check (the head it was decided on,
-- when, whether it waited for CI or failed) and last event. A new server
-- copy, or the same one after a restart, starts from them, so a pull
-- request checked on the same head within its pace isn't checked again
-- just because the copy is new. Every copy writes, merging by time: the
-- later check or listing wins. Rows of closed pull requests are deleted
-- when the sweep lists the repository, a repository's rows when it has
-- been quiet past the sweep's stop (sweepStopAfter), and both are capped.
CREATE TABLE IF NOT EXISTS sweep_repos (
	repo   text PRIMARY KEY,
	active timestamptz NOT NULL,
	listed timestamptz,
	busy   boolean NOT NULL DEFAULT false
);
CREATE INDEX IF NOT EXISTS sweep_repos_active ON sweep_repos (active);

CREATE TABLE IF NOT EXISTS sweep_pulls (
	repo       text NOT NULL,
	number     integer NOT NULL,
	head       text NOT NULL DEFAULT '',
	checked_at timestamptz,
	ci_since   timestamptz,
	failed     boolean NOT NULL DEFAULT false,
	event_at   timestamptz,
	PRIMARY KEY (repo, number)
);

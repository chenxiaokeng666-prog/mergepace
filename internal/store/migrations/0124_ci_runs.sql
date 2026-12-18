-- Each repository's recent CI runs and jobs (#3500), kept from the git
-- host's workflow run and workflow job events and from the backstop reads,
-- so the runner wait and main's state are read here instead of asking the
-- git host each time, and every server copy and a restart share them.
-- Keyed by the repository (lower case) and the git host's address (host);
-- "Delete this organization's data" deletes them by repository.
-- The writer keeps each repository's newest runs and jobs only (by
-- creation), and never lets an older copy of a row replace a newer one.
CREATE TABLE IF NOT EXISTS ci_runs (
	host           text NOT NULL,
	repo           text NOT NULL,
	run_id         bigint NOT NULL,
	attempt        integer NOT NULL DEFAULT 0,
	name           text NOT NULL DEFAULT '',
	path           text NOT NULL DEFAULT '',
	branch         text NOT NULL DEFAULT '',
	sha            text NOT NULL DEFAULT '',
	event          text NOT NULL DEFAULT '',
	status         text NOT NULL DEFAULT '',
	conclusion     text NOT NULL DEFAULT '',
	url            text NOT NULL DEFAULT '',
	created_at     timestamptz NOT NULL,
	run_started_at timestamptz,
	updated_at     timestamptz NOT NULL,
	saved_at       timestamptz NOT NULL,
	PRIMARY KEY (repo, host, run_id)
);
CREATE INDEX IF NOT EXISTS ci_runs_newest ON ci_runs (repo, host, created_at DESC, run_id DESC);

CREATE TABLE IF NOT EXISTS ci_jobs (
	host         text NOT NULL,
	repo         text NOT NULL,
	job_id       bigint NOT NULL,
	run_id       bigint NOT NULL,
	attempt      integer NOT NULL DEFAULT 0,
	status       text NOT NULL DEFAULT '',
	conclusion   text NOT NULL DEFAULT '',
	created_at   timestamptz NOT NULL,
	started_at   timestamptz,
	completed_at timestamptz,
	saved_at     timestamptz NOT NULL,
	PRIMARY KEY (repo, host, job_id)
);
CREATE INDEX IF NOT EXISTS ci_jobs_run ON ci_jobs (repo, host, run_id, attempt);
CREATE INDEX IF NOT EXISTS ci_jobs_newest ON ci_jobs (repo, host, created_at DESC, job_id DESC);

-- When each repository's newest workflow run and workflow job events
-- arrived: while they keep arriving the rows above are up to date, and
-- once they stop for a while the git host is read again.
CREATE TABLE IF NOT EXISTS ci_events (
	host    text NOT NULL,
	repo    text NOT NULL,
	runs_at timestamptz,
	jobs_at timestamptz,
	PRIMARY KEY (repo, host)
);

-- Quarantined flaky tests (#3940): a test that failed on the default
-- branch and then passed on a re-run of the same commit. While its flaky
-- test issue is open, a failure of only quarantined tests doesn't count
-- the default branch as red. One row per repository (lower case) and test
-- name (as the flaky test issue's title names it), with the job and
-- commit it was seen on, its issue once found (0 until then) and when it
-- was added. Only Mergepace's own flaky facts add a row, never text from
-- an issue or a comment; a row ends when its issue is read as closed. The
-- writer keeps at most the router's cap per repository.
CREATE TABLE IF NOT EXISTS quarantine (
	repo     text NOT NULL,
	test     text NOT NULL,
	job      text NOT NULL DEFAULT '',
	sha      text NOT NULL DEFAULT '',
	issue    integer NOT NULL DEFAULT 0,
	added_at timestamptz NOT NULL,
	PRIMARY KEY (repo, test)
);

-- The tests a finished, failed CI job attempt named (#3940), by the
-- attempt's ID on the git host: they never change, so a restart or
-- another server copy doesn't read them again. named is false when the
-- attempt named no tests (or failed only because of its runner). The
-- writer deletes rows older than a week and keeps at most a cap per
-- repository.
CREATE TABLE IF NOT EXISTS quarantine_reads (
	repo       text NOT NULL,
	attempt_id bigint NOT NULL,
	tests      text[] NOT NULL DEFAULT '{}',
	named      boolean NOT NULL DEFAULT false,
	saved_at   timestamptz NOT NULL,
	PRIMARY KEY (repo, attempt_id)
);
CREATE INDEX IF NOT EXISTS quarantine_reads_saved ON quarantine_reads (repo, saved_at);

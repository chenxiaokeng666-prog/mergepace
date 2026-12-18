-- A task that waits for an open pull request (#3522): add_files refused a
-- file the task needed because that pull request holds it, so next_task
-- and claim_task skip the task until the pull request merges or closes.
-- Only Mergepace's own refusal writes a row, never text from an issue or a
-- comment. One row per repository (lower case), task ref (lower case) and
-- pull request, with the first file refused and when; rows end when the
-- router sees the pull request no longer open, and the writer bounds each
-- repository's rows by age and count.
CREATE TABLE IF NOT EXISTS task_waits (
	repo     text NOT NULL,
	task     text NOT NULL,
	pr       integer NOT NULL,
	file     text NOT NULL DEFAULT '',
	saved_at timestamptz NOT NULL,
	PRIMARY KEY (repo, task, pr)
);
CREATE INDEX IF NOT EXISTS task_waits_repo_pr ON task_waits (repo, pr);

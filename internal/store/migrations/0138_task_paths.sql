-- The paths a person with write access kept for a task that has no Paths
-- line (#4123): Today suggests files from the task's text and the
-- repository's tree, and "Use these" keeps them here. Routing uses them as
-- the task's paths until a Paths line appears on the task, which wins and
-- drops the row. Only that press writes a row, never text from an issue by
-- itself. One row per repository (lower case) and task ref (lower case);
-- the writer bounds each repository's rows by count.
CREATE TABLE IF NOT EXISTS task_paths (
	repo    text NOT NULL,
	task    text NOT NULL,
	paths   text[] NOT NULL,
	kept_by text NOT NULL DEFAULT '',
	kept_at timestamptz NOT NULL,
	PRIMARY KEY (repo, task)
);

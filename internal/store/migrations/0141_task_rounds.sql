-- Review rounds per task (#316; docs/design/usage/README.md, "Per task"):
-- each "changes asked" on a task's pull requests that the dispatcher acts
-- on is one row, kept once per review (review_id: the code host's review
-- or the verdict comment), with the pull request and when it was asked.
-- After "Most review rounds" of them (3 unless changed) the task is set
-- aside: next_task skips it (task_held review_rounds) and no builder is
-- started for its requested changes. Repositories are lower case, tasks
-- refs ("#12"). At most 5,000 rows per repository, the oldest first out
-- (RecordTaskRounds).
CREATE TABLE IF NOT EXISTS task_rounds (
    repo      text NOT NULL,
    task      text NOT NULL,
    review_id text NOT NULL,
    pr        integer NOT NULL DEFAULT 0,
    asked_at  timestamptz NOT NULL,
    PRIMARY KEY (repo, task, review_id)
);
CREATE INDEX IF NOT EXISTS task_rounds_at ON task_rounds (repo, asked_at);

-- Per task: when a person signed in on the web last pressed "Hand it out
-- again" (reset_at, by reset_by): only rounds asked after it count. And
-- when Mergepace last added the agent-needs-person label to the task's
-- issue (labelled_at), so it is added once per set-aside, never on every
-- run. At most 1,000 rows per repository, the oldest first out.
CREATE TABLE IF NOT EXISTS task_round_marks (
    repo        text NOT NULL,
    task        text NOT NULL,
    reset_at    timestamptz,
    reset_by    text NOT NULL DEFAULT '',
    labelled_at timestamptz,
    at          timestamptz NOT NULL,
    PRIMARY KEY (repo, task)
);
CREATE INDEX IF NOT EXISTS task_round_marks_at ON task_round_marks (repo, at);

-- The text of each task that counts as approved (#5319; trust design §7,
-- "Task text that changed after it was approved"): the hash of the task's
-- text (an issue's body, so its Paths: and After: lines too) when a person
-- with write access added the task label or edited it (approved_key, with
-- approved_by and approved_at; '' when nothing is approved yet), or when
-- Mergepace first saw a task labelled before this was kept (approved_by
-- ''). edited_by and edited_at are set when someone without write access,
-- or someone whose access couldn't be read, edited it after that: the task
-- is held (task_held edited_after_label) until a person with write access
-- labels or edits it again. One row per repository (lower case) and task
-- ("#12"). At most 5,000 rows per repository: past it the oldest that
-- aren't held go first (SaveTaskText).
CREATE TABLE IF NOT EXISTS task_label_edits (
    repo         text NOT NULL,
    task         text NOT NULL,
    approved_key text NOT NULL DEFAULT '',
    approved_by  text NOT NULL DEFAULT '',
    approved_at  timestamptz,
    edited_by    text NOT NULL DEFAULT '',
    edited_at    timestamptz,
    changed_at   timestamptz NOT NULL,
    PRIMARY KEY (repo, task)
);
CREATE INDEX IF NOT EXISTS task_label_edits_at ON task_label_edits (repo, changed_at);

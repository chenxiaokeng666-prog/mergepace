-- Tasks a person allowed while the ideas setting is decide (#2649; launch
-- design, "A ready-made team" part 4, "Ideas without the owner"): with it,
-- a task whose Paths line is missing or could reach agent rules,
-- .mergepace.yml or CI is held (task_held needs_person) until a signed-in
-- person with write access allows it. One row per repository (lower case)
-- and task ("#12"); paths_key is the hash of the Paths line the allow was
-- given for (route.PathsKey): when the line changes, the allow no longer
-- counts. Allowing again replaces the row. At most 1,000 rows per
-- repository, the oldest allows first out (AllowTask).
CREATE TABLE IF NOT EXISTS task_allows (
    repo       text NOT NULL,
    task       text NOT NULL,
    paths_key  text NOT NULL,
    allowed_by text NOT NULL DEFAULT '',
    allowed_at timestamptz NOT NULL,
    PRIMARY KEY (repo, task)
);
CREATE INDEX IF NOT EXISTS task_allows_at ON task_allows (repo, allowed_at);

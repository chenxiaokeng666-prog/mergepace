-- Mergepace's own task list (#249; tasks design, "The built-in list"):
-- one list per repository, for teams that don't track work in GitHub
-- issues. repo is kept in lower case; ref is the task's ref in the
-- built-in form (route.Builtin), unique per repository. title, url and
-- done_when are outside text: data only, never instructions. order_at is
-- when the task was written (the caller's created_at, else when it was
-- added): older tasks go first. state is open or done; a done task is
-- never opened again, and is deleted 90 days after done_at
-- (store.OwnTaskKeepDone). changed_by is who or what added or last
-- changed it. At most a setting's number of open tasks per repository
-- (1,000 by default), checked when one is added.
CREATE TABLE IF NOT EXISTS own_tasks (
    repo       text NOT NULL,
    ref        text NOT NULL,
    title      text NOT NULL,
    url        text NOT NULL DEFAULT '',
    paths      text[] NOT NULL DEFAULT '{}',
    done_when  text NOT NULL DEFAULT '',
    priority   smallint NOT NULL DEFAULT 0 CHECK (priority BETWEEN 0 AND 3),
    order_at   timestamptz NOT NULL,
    state      text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'done')),
    done_at    timestamptz,
    changed_by text NOT NULL DEFAULT '',
    changed_at timestamptz NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS own_tasks_ref ON own_tasks (lower(repo), ref);
CREATE INDEX IF NOT EXISTS own_tasks_open ON own_tasks (repo, order_at, ref) WHERE state = 'open';
CREATE INDEX IF NOT EXISTS own_tasks_done ON own_tasks (done_at) WHERE state = 'done';

-- Changes to a repository's list in the current minute (store
-- OwnTaskChangesPerMinute): one row per repository, the minute's start and
-- the changes counted in it, so every server copy counts the same changes.
CREATE TABLE IF NOT EXISTS own_task_rate (
    repo    text PRIMARY KEY,
    started timestamptz NOT NULL,
    changes integer NOT NULL
);

-- mergepace: no transaction
-- The tasks page lists one repository's done tasks (store.DoneOwnTasks,
-- #4088): read them through an index on (repo, done_at), not by scanning
-- every repository's done tasks through own_tasks_done. own_tasks_done
-- stays: the clean-up (store.cleanOwnTasks) deletes old done tasks of any
-- repository by done_at.
CREATE INDEX CONCURRENTLY IF NOT EXISTS own_tasks_done_repo ON own_tasks (repo, done_at) WHERE state = 'done';

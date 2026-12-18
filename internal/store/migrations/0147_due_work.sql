-- Background work that is due (#4898, the due-work scheduler of #4895):
-- one row per job and repository ('' for a server-wide job), saved so a
-- restart or another server copy resumes from it rather than from an
-- empty memory. A copy takes a row's short lease (holder, held_until)
-- before it runs the pair, so two copies never run it at once. next_due
-- is NULL while the pair has nothing due until an event wakes it (a long
-- quiet); failures counts the runs that failed in a row, for the pair's
-- own back-off. A job's rows for repositories it no longer runs for are
-- dropped when the job's list is read again.
CREATE TABLE IF NOT EXISTS due_work (
    job        text        NOT NULL,
    repo       text        NOT NULL, -- lower-case owner/name, '' server-wide
    next_due   timestamptz,
    last_run   timestamptz,
    failures   integer     NOT NULL DEFAULT 0,
    holder     text        NOT NULL DEFAULT '',
    held_until timestamptz,
    PRIMARY KEY (repo, job) -- repo first, for deleting an organization's rows
);
CREATE INDEX IF NOT EXISTS due_work_job ON due_work (job, next_due);

-- Claims given back per task (#5114): each release_claim (or a claim given
-- back another way) is one row, with when (given_at) and a mark of the
-- task's text and Paths line at the time (mark, '' when unknown). After two
-- in a row with no pull request for the task, it is set aside: next_task
-- and claim_task skip it (task_held given_back) until a person hands it
-- out again, its issue changes, or a pull request for it opens. Those
-- delete the rows up to then, so the count starts over. Repositories are
-- lower case, tasks refs ("#12"). At most 5,000 rows per repository, the
-- oldest first out (SaveTaskGiveBack).
CREATE TABLE IF NOT EXISTS task_givebacks (
    repo     text NOT NULL,
    task     text NOT NULL,
    given_at timestamptz NOT NULL,
    mark     text NOT NULL DEFAULT '',
    PRIMARY KEY (repo, task, given_at)
);
CREATE INDEX IF NOT EXISTS task_givebacks_at ON task_givebacks (repo, given_at);

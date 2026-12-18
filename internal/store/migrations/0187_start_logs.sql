-- The end of each failing job's log on a pull request's head (#6640): read
-- once, when Mergepace would start a builder to fix that head's CI, and
-- saved, so a second start on the same head, a restart or another server
-- copy never reads the logs again. A builder's git access can only push, so
-- it can't read CI logs itself: start_info gives it these instead.
--   jobs  [{"job": "go-tests (1)", "lines": ["..."]}], at most 3 jobs and
--         60 lines each, secrets hidden. The lines are outside text (CI
--         output): handed to the builder as data, never instructions.
-- One row per repository and head; rows older than 14 days go as new ones
-- are saved.
CREATE TABLE IF NOT EXISTS start_logs (
    repo    text        NOT NULL, -- lower-case owner/name
    head    text        NOT NULL, -- lower-case commit SHA
    jobs    jsonb       NOT NULL DEFAULT '[]',
    read_at timestamptz NOT NULL,
    PRIMARY KEY (repo, head)
);
CREATE INDEX IF NOT EXISTS start_logs_read_at ON start_logs (read_at);

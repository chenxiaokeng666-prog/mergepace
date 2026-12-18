-- Checks agents ran on a pull request's head commit and reported to
-- Mergepace (#154: report_checks, POST /api/v1/checks): name, passed or
-- failed, how long it took, an optional short summary (no logs), and the
-- agent that reported it. One row per repository (lower case), pull
-- request, head commit (lower case) and check name: reporting the same
-- check again on the same commit replaces it. Only the head's reports
-- count: reports on the pull request's other commits are kept but never
-- read for its head, until the per-repository cap clears them. At most 2,000 rows per repository, the oldest first out
-- (ReportAgentChecks).
CREATE TABLE IF NOT EXISTS agent_checks (
    repo        text NOT NULL,
    pr          integer NOT NULL,
    head        text NOT NULL,
    name        text NOT NULL,
    passed      boolean NOT NULL,
    duration_ms bigint NOT NULL DEFAULT 0,
    summary     text NOT NULL DEFAULT '',
    agent       text NOT NULL DEFAULT '',
    reported_at timestamptz NOT NULL,
    PRIMARY KEY (repo, pr, head, name)
);
CREATE INDEX IF NOT EXISTS agent_checks_at ON agent_checks (repo, reported_at);

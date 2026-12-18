-- Agents' usage (docs/design/usage/README.md, "Data › Tables"): the reports
-- they send, and the reservations, assumed usage and 10-minute buckets that
-- budgets will count (filled from build step U12 on). Only numbers, IDs,
-- names and times: never prompt or transcript text. Repository names
-- compare without case, like everywhere else. Kept 400 days (buckets 8
-- days, DeleteOldUsage).

-- One usage report. A report_id is new once per repository; a repeat is
-- ignored. A count left NULL wasn't reported, which isn't the same as 0.
CREATE TABLE IF NOT EXISTS usage_reports (
    id               bigserial PRIMARY KEY,
    received_at      timestamptz NOT NULL,
    repo             text NOT NULL,
    report_id        text NOT NULL,
    start_id         text NOT NULL DEFAULT '',
    agent            text NOT NULL DEFAULT '',   -- the agent's stable name
    login            text NOT NULL DEFAULT '',   -- the account that sent it
    run              bytea,                      -- first 16 bytes of the SHA-256 of the agent's run ID
    role             text NOT NULL DEFAULT '',   -- builder, reviewer, planner, other
    task             text NOT NULL DEFAULT '',
    pr               integer NOT NULL DEFAULT 0,
    kind             text NOT NULL DEFAULT '',   -- final, snapshot
    started_at       timestamptz,
    ended_at         timestamptz,
    end_reason       text NOT NULL DEFAULT '',   -- done, no_work, run_limit, plan_limit, budget, error, other
    tokens_read        bigint,
    tokens_written     bigint,
    tokens_cache_read  bigint,
    tokens_cache_write bigint,
    tokens_reasoning   bigint,
    models           jsonb NOT NULL DEFAULT '[]', -- [{model, read, written, cache_read, cache_write, reasoning}]
    plan             jsonb NOT NULL DEFAULT '[]', -- [{window, used_percent, resets_at}]
    cost_micros      bigint,
    cost_currency    text NOT NULL DEFAULT '',
    cost_estimate    boolean NOT NULL DEFAULT false,
    steps            bigint,
    findings_high    bigint,                      -- NULL when no findings were reported
    findings_medium  bigint,
    findings_low     bigint,
    source           text NOT NULL DEFAULT '',
    ignored_by       text NOT NULL DEFAULT '',
    ignored_at       timestamptz                  -- NULL unless someone chose "Ignore this report"
);
CREATE UNIQUE INDEX IF NOT EXISTS usage_reports_key ON usage_reports (lower(repo), report_id);
CREATE INDEX IF NOT EXISTS usage_reports_repo_at ON usage_reports (lower(repo), received_at, id);
CREATE INDEX IF NOT EXISTS usage_reports_start ON usage_reports (lower(repo), start_id) WHERE start_id <> '';
CREATE INDEX IF NOT EXISTS usage_reports_at ON usage_reports (received_at);

-- Usage set aside for one hand-out until its run reports or is assumed.
CREATE TABLE IF NOT EXISTS usage_reservations (
    id           bigserial PRIMARY KEY,
    repo         text NOT NULL,
    start_id     text NOT NULL DEFAULT '',   -- '' for agents that poll
    claim_id     text NOT NULL DEFAULT '',
    task         text NOT NULL DEFAULT '',
    pr           integer NOT NULL DEFAULT 0,
    kind         text NOT NULL,              -- setup, task, fix, review, merger
    tier         text NOT NULL DEFAULT '',
    high_end     double precision NOT NULL DEFAULT 0, -- usage reserved
    used         double precision NOT NULL DEFAULT 0, -- reported usage set against it
    created      timestamptz NOT NULL,
    released_at  timestamptz,                -- NULL while open
    released_why text NOT NULL DEFAULT ''    -- final, assumed, claim_end, takeover_moved
);
CREATE INDEX IF NOT EXISTS usage_reservations_open ON usage_reservations (lower(repo)) WHERE released_at IS NULL;
CREATE INDEX IF NOT EXISTS usage_reservations_start ON usage_reservations (lower(repo), start_id) WHERE start_id <> '';
CREATE INDEX IF NOT EXISTS usage_reservations_created ON usage_reservations (created);

-- Usage counted for a start that never reported, once per start.
CREATE TABLE IF NOT EXISTS usage_assumed (
    repo       text NOT NULL,
    start_id   text NOT NULL,
    amount     double precision NOT NULL,
    written_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS usage_assumed_key ON usage_assumed (lower(repo), start_id);
CREATE INDEX IF NOT EXISTS usage_assumed_at ON usage_assumed (written_at);

-- Usage per budget level and tier, in 10-minute buckets, written only for
-- levels that have a budget. Kept 8 days.
CREATE TABLE IF NOT EXISTS usage_buckets (
    level_kind text NOT NULL,                -- repository, organization, project, server …
    level_key  text NOT NULL,                -- compared without case
    tier       text NOT NULL DEFAULT '',
    bucket     timestamptz NOT NULL,         -- the bucket's start, on a 10-minute mark
    reported   double precision NOT NULL DEFAULT 0,
    assumed    double precision NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS usage_buckets_key ON usage_buckets (level_kind, lower(level_key), tier, bucket);
CREATE INDEX IF NOT EXISTS usage_buckets_at ON usage_buckets (bucket);

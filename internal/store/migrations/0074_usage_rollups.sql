-- Usage rollups (docs/design/usage/README.md, "Data › Tables", build step
-- U8): per run, per task round, per day and the estimates, rewritten by the
-- stats worker from the usage reports and events (ReplaceUsageRollups,
-- ReplaceUsageEstimates). Only numbers, IDs, names and times: never prompt
-- or transcript text. Repository names compare without case, like
-- everywhere else. A usage or token count left NULL is not known, which
-- isn't the same as 0. Runs and tasks are kept retention.raw_days (400
-- days unless set), days 3 years (DeleteOldUsageRollups); estimates are
-- rewritten whole.
--
-- The tables are new and empty, so their indexes are built here, in the
-- migration's transaction; stats_pulls only gains columns with constant
-- defaults, which rewrites nothing.

-- One agent run: a start ID, or an agent and when its visit started (as
-- stats_runs).
CREATE TABLE IF NOT EXISTS usage_runs (
    repo            text NOT NULL,
    run             text NOT NULL,
    agent           text NOT NULL DEFAULT '',   -- the agent's stable name
    login           text NOT NULL DEFAULT '',
    role            text NOT NULL DEFAULT '',   -- builder, reviewer, planner, other
    tier            text NOT NULL DEFAULT '',
    launcher        text NOT NULL DEFAULT '',   -- the launcher's ID; '' when not started by Mergepace
    started         timestamptz NOT NULL,
    ended           timestamptz,                -- NULL while it runs
    setup_seconds   bigint NOT NULL DEFAULT 0,  -- start to first call
    working_seconds bigint NOT NULL DEFAULT 0,
    tests_seconds   bigint NOT NULL DEFAULT 0,  -- waiting for tests
    tokens_read        bigint,
    tokens_written     bigint,
    tokens_cache_read  bigint,
    tokens_cache_write bigint,
    tokens_reasoning   bigint,
    usage           double precision,           -- weighted usage; NULL when not known
    cost_micros     bigint,
    cost_currency   text NOT NULL DEFAULT '',
    cost_estimate   boolean NOT NULL DEFAULT false,
    status          text NOT NULL CHECK (status IN ('reported', 'partial', 'not_known')),
    assumed         double precision NOT NULL DEFAULT 0, -- usage assumed for budgets
    end_reason      text NOT NULL DEFAULT '',
    steps           bigint,
    tasks           text[] NOT NULL DEFAULT '{}',
    prs             integer[] NOT NULL DEFAULT '{}',
    computed_at     timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS usage_runs_key ON usage_runs (lower(repo), run);
CREATE INDEX IF NOT EXISTS usage_runs_repo_started ON usage_runs (lower(repo), started);
CREATE INDEX IF NOT EXISTS usage_runs_started ON usage_runs (started);

-- One round of a task (1 for its first pull request, 2 after a redo …),
-- from when an agent took it.
CREATE TABLE IF NOT EXISTS usage_tasks (
    repo            text NOT NULL,
    task            text NOT NULL,
    round           integer NOT NULL DEFAULT 1,
    taken           timestamptz NOT NULL,
    ended           timestamptz,                -- NULL while open
    estimate_median double precision,           -- the estimate shown; NULL when none was
    estimate_low    double precision,
    estimate_high   double precision,
    estimate_confidence text NOT NULL DEFAULT '',
    estimate_group  integer NOT NULL DEFAULT 0, -- 1 (most similar) to 6 (fixed default); 0: none shown
    usage           double precision,           -- actual; NULL when not known
    seconds         bigint,                     -- taken to merged; NULL until merged
    review_rounds   integer NOT NULL DEFAULT 0,
    files_outside_paths integer NOT NULL DEFAULT 0,
    set_aside       boolean NOT NULL DEFAULT false,
    reverted        boolean NOT NULL DEFAULT false,
    bugs            integer NOT NULL DEFAULT 0, -- bugs that point back ("Caused by:")
    computed_at     timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS usage_tasks_key ON usage_tasks (lower(repo), task, round);
CREATE INDEX IF NOT EXISTS usage_tasks_repo_taken ON usage_tasks (lower(repo), taken);
CREATE INDEX IF NOT EXISTS usage_tasks_taken ON usage_tasks (taken);

-- A repository's usage on one UTC day, per agent, role, tier and model.
-- Sums cover the runs that reported (runs_reported); runs_not_known counts
-- the rest, never added as 0.
CREATE TABLE IF NOT EXISTS usage_daily (
    repo   text NOT NULL,
    day    date NOT NULL,
    agent  text NOT NULL DEFAULT '',
    role   text NOT NULL DEFAULT '',
    tier   text NOT NULL DEFAULT '',
    model  text NOT NULL DEFAULT '',
    usage  double precision,                    -- NULL when no run reported
    tokens_read        bigint,
    tokens_written     bigint,
    tokens_cache_read  bigint,
    tokens_cache_write bigint,
    tokens_reasoning   bigint,
    runs_reported  integer NOT NULL DEFAULT 0,
    runs_not_known integer NOT NULL DEFAULT 0,
    assumed        double precision NOT NULL DEFAULT 0,
    thrown_away    jsonb NOT NULL DEFAULT '{}', -- usage on work thrown away: kind → usage
    holds          jsonb NOT NULL DEFAULT '{}', -- holds: code → 24 counts, one per UTC hour
    computed_at    timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS usage_daily_key ON usage_daily (lower(repo), day, agent, role, tier, model);
CREATE INDEX IF NOT EXISTS usage_daily_day ON usage_daily (day);

-- The estimate for one group of samples, rewritten whole for a repository.
CREATE TABLE IF NOT EXISTS usage_estimates (
    repo    text NOT NULL,
    role    text NOT NULL DEFAULT '',
    tier    text NOT NULL DEFAULT '',
    area    text NOT NULL DEFAULT '',
    size    text NOT NULL DEFAULT '',
    samples integer NOT NULL DEFAULT 0,
    p20     double precision NOT NULL DEFAULT 0,
    p50     double precision NOT NULL DEFAULT 0,
    p80     double precision NOT NULL DEFAULT 0,
    updated timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS usage_estimates_key ON usage_estimates (lower(repo), role, tier, area, size);

-- A pull request's usage: its task's builder usage, review usage tied to
-- it and merger runs; NULL when not known. Review rounds: changes-asked
-- parts + 1, 0 until computed.
ALTER TABLE stats_pulls ADD COLUMN IF NOT EXISTS usage double precision;
ALTER TABLE stats_pulls ADD COLUMN IF NOT EXISTS review_usage double precision;
ALTER TABLE stats_pulls ADD COLUMN IF NOT EXISTS review_rounds integer NOT NULL DEFAULT 0;

-- The numbers behind the stats pages (docs/design/stats/README.md, "What is
-- stored for the numbers"). The stats worker rewrites them from the saved
-- events with upserts, so a restart or a second server copy computes the
-- same rows. Repository names compare without case, like everywhere else.
--
-- Parts of a pull request's life (internal/stats): agent, free_task,
-- working, tests, fix_tests, fix_review, review_agent, review_people, merge,
-- held, unknown. Each has its seconds and the times it started.

-- One agent pull request. Kept 90 days after it ended.
CREATE TABLE IF NOT EXISTS stats_pulls (
    repo        text NOT NULL,
    pr          integer NOT NULL,
    task        text NOT NULL DEFAULT '',   -- the task its text names
    agent       text NOT NULL DEFAULT '',   -- the agent's stable name, or the account
    opened      timestamptz NOT NULL,
    ended       timestamptz,                -- NULL while open
    outcome     text NOT NULL DEFAULT 'open', -- open, merged, closed, unknown_end
    agent_seconds bigint NOT NULL DEFAULT 0,
    agent_starts integer NOT NULL DEFAULT 0,
    free_task_seconds bigint NOT NULL DEFAULT 0,
    free_task_starts integer NOT NULL DEFAULT 0,
    working_seconds bigint NOT NULL DEFAULT 0,
    working_starts integer NOT NULL DEFAULT 0,
    tests_seconds bigint NOT NULL DEFAULT 0,
    tests_starts integer NOT NULL DEFAULT 0,
    fix_tests_seconds bigint NOT NULL DEFAULT 0,
    fix_tests_starts integer NOT NULL DEFAULT 0,
    fix_review_seconds bigint NOT NULL DEFAULT 0,
    fix_review_starts integer NOT NULL DEFAULT 0,
    review_agent_seconds bigint NOT NULL DEFAULT 0,
    review_agent_starts integer NOT NULL DEFAULT 0,
    review_people_seconds bigint NOT NULL DEFAULT 0,
    review_people_starts integer NOT NULL DEFAULT 0,
    merge_seconds bigint NOT NULL DEFAULT 0,
    merge_starts integer NOT NULL DEFAULT 0,
    held_seconds bigint NOT NULL DEFAULT 0,
    held_starts integer NOT NULL DEFAULT 0,
    unknown_seconds bigint NOT NULL DEFAULT 0,
    unknown_starts integer NOT NULL DEFAULT 0,
    reviewed             integer NOT NULL DEFAULT 0, -- reviews of it
    changes_asked        integer NOT NULL DEFAULT 0,
    commits              integer NOT NULL DEFAULT 0,
    commits_with_results integer NOT NULL DEFAULT 0,
    commits_failed       integer NOT NULL DEFAULT 0,
    tests_stopped        integer NOT NULL DEFAULT 0, -- test runs stopped
    redone      boolean NOT NULL DEFAULT false,
    reopened    boolean NOT NULL DEFAULT false,
    broke_main  boolean NOT NULL DEFAULT false,
    computed_at timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_pulls_key ON stats_pulls (lower(repo), pr);
CREATE INDEX IF NOT EXISTS stats_pulls_ended ON stats_pulls (ended) WHERE ended IS NOT NULL;

-- One round of a task: 1 for its first pull request, 2 after a redo …
-- Kept 90 days after it ended.
CREATE TABLE IF NOT EXISTS stats_tasks (
    repo              text NOT NULL,
    task              text NOT NULL,
    round             integer NOT NULL DEFAULT 1,
    seen              timestamptz NOT NULL,
    first_held        timestamptz,          -- NULL until something held it
    taken             timestamptz,          -- NULL until an agent took it
    pr                integer NOT NULL DEFAULT 0,
    ended             timestamptz,          -- NULL while open
    outcome           text NOT NULL DEFAULT 'open', -- pr, given_back, ran_out, open
    agent_seconds     bigint NOT NULL DEFAULT 0, -- waiting for an agent
    free_task_seconds bigint NOT NULL DEFAULT 0, -- waiting for its files to be free
    blockers          text[] NOT NULL DEFAULT '{}', -- the tasks and pull requests it waited on
    computed_at       timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_tasks_key ON stats_tasks (lower(repo), task, round);
CREATE INDEX IF NOT EXISTS stats_tasks_ended ON stats_tasks (ended) WHERE ended IS NOT NULL;

-- A repository's numbers for one UTC day, for the whole repository (agent
-- '') and per agent. Every count a suggestion rule reads ("What each rule
-- reads"). Kept 90 days.
--
-- Histograms (time_to_merge, test_wait): 17 counts, one per bucket of
-- at most 5, 10, 15, 20, 30, 45 min, 1, 1.5, 2, 3, 4, 6, 8, 12, 24, 48 h,
-- then one for longer (stats.Buckets).
CREATE TABLE IF NOT EXISTS stats_daily (
    repo  text NOT NULL,
    day   date NOT NULL,
    agent text NOT NULL DEFAULT '',
    agent_seconds bigint NOT NULL DEFAULT 0,
    agent_starts integer NOT NULL DEFAULT 0,
    agent_longest_seconds bigint NOT NULL DEFAULT 0,
    free_task_seconds bigint NOT NULL DEFAULT 0,
    free_task_starts integer NOT NULL DEFAULT 0,
    free_task_longest_seconds bigint NOT NULL DEFAULT 0,
    working_seconds bigint NOT NULL DEFAULT 0,
    working_starts integer NOT NULL DEFAULT 0,
    working_longest_seconds bigint NOT NULL DEFAULT 0,
    tests_seconds bigint NOT NULL DEFAULT 0,
    tests_starts integer NOT NULL DEFAULT 0,
    tests_longest_seconds bigint NOT NULL DEFAULT 0,
    fix_tests_seconds bigint NOT NULL DEFAULT 0,
    fix_tests_starts integer NOT NULL DEFAULT 0,
    fix_tests_longest_seconds bigint NOT NULL DEFAULT 0,
    fix_review_seconds bigint NOT NULL DEFAULT 0,
    fix_review_starts integer NOT NULL DEFAULT 0,
    fix_review_longest_seconds bigint NOT NULL DEFAULT 0,
    review_agent_seconds bigint NOT NULL DEFAULT 0,
    review_agent_starts integer NOT NULL DEFAULT 0,
    review_agent_longest_seconds bigint NOT NULL DEFAULT 0,
    review_people_seconds bigint NOT NULL DEFAULT 0,
    review_people_starts integer NOT NULL DEFAULT 0,
    review_people_longest_seconds bigint NOT NULL DEFAULT 0,
    merge_seconds bigint NOT NULL DEFAULT 0,
    merge_starts integer NOT NULL DEFAULT 0,
    merge_longest_seconds bigint NOT NULL DEFAULT 0,
    held_seconds bigint NOT NULL DEFAULT 0,
    held_starts integer NOT NULL DEFAULT 0,
    held_longest_seconds bigint NOT NULL DEFAULT 0,
    unknown_seconds bigint NOT NULL DEFAULT 0,
    unknown_starts integer NOT NULL DEFAULT 0,
    unknown_longest_seconds bigint NOT NULL DEFAULT 0,
    review_people_default_seconds bigint NOT NULL DEFAULT 0,
    review_people_default_starts integer NOT NULL DEFAULT 0,
    review_people_default_longest_seconds bigint NOT NULL DEFAULT 0,
    main_breaks                  integer NOT NULL DEFAULT 0,
    main_red_seconds             bigint NOT NULL DEFAULT 0,
    main_red_seconds_after_merge bigint NOT NULL DEFAULT 0,
    reviewer_runs                integer NOT NULL DEFAULT 0,
    reviewer_gap_seconds         bigint NOT NULL DEFAULT 0, -- between reviewer runs, summed
    starts_held_budget           integer NOT NULL DEFAULT 0,
    starts_held_limit            integer NOT NULL DEFAULT 0,
    commits_with_results         integer NOT NULL DEFAULT 0,
    commits_failed               integer NOT NULL DEFAULT 0,
    tests_runs                   integer NOT NULL DEFAULT 0,
    tests_stopped                integer NOT NULL DEFAULT 0,
    tests_stopped_minutes        bigint NOT NULL DEFAULT 0,
    prs_reviewed                 integer NOT NULL DEFAULT 0,
    prs_changes_asked            integer NOT NULL DEFAULT 0,
    changes_asked                integer NOT NULL DEFAULT 0, -- changes_asked parts
    tasks_taken                  integer NOT NULL DEFAULT 0,
    tasks_given_back             integer NOT NULL DEFAULT 0,
    tasks_ran_out                integer NOT NULL DEFAULT 0,
    task_asked        jsonb NOT NULL DEFAULT '{}', -- task_asked answers: code → count
    time_to_merge     integer[] NOT NULL DEFAULT '{}',
    test_wait         integer[] NOT NULL DEFAULT '{}',
    may_be_incomplete boolean NOT NULL DEFAULT false,
    computed_at       timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_daily_key ON stats_daily (lower(repo), day, agent);
CREATE INDEX IF NOT EXISTS stats_daily_day ON stats_daily (day);

-- One agent run: a start ID, or an agent and when its visit started. Kept
-- 30 days.
CREATE TABLE IF NOT EXISTS stats_runs (
    repo          text NOT NULL,
    run           text NOT NULL,
    agent         text NOT NULL DEFAULT '',
    role          text NOT NULL DEFAULT '',
    started       timestamptz NOT NULL,
    ended         timestamptz,              -- NULL while it runs
    did_something boolean NOT NULL DEFAULT false,
    answers       jsonb NOT NULL DEFAULT '{}', -- answers by code: code → count
    computed_at   timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_runs_key ON stats_runs (lower(repo), run);
CREATE INDEX IF NOT EXISTS stats_runs_started ON stats_runs (started);

-- A file several open pull requests changed at once, or tasks waited for,
-- per day. Kept 90 days.
CREATE TABLE IF NOT EXISTS stats_files (
    repo           text NOT NULL,
    day            date NOT NULL,
    path           text NOT NULL,
    most_open      integer NOT NULL DEFAULT 0, -- most open pull requests on it at once
    pulls          integer NOT NULL DEFAULT 0,
    tasks_waited   integer NOT NULL DEFAULT 0,
    waited_seconds bigint NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_files_key ON stats_files (lower(repo), day, path);
CREATE INDEX IF NOT EXISTS stats_files_day ON stats_files (day);

-- A task or pull request other tasks waited on, per day. Kept 90 days.
CREATE TABLE IF NOT EXISTS stats_blockers (
    repo           text NOT NULL,
    day            date NOT NULL,
    blocker        text NOT NULL,              -- #44 for a task, pr:44 for a pull request
    tasks_waited   integer NOT NULL DEFAULT 0,
    waited_seconds bigint NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_blockers_key ON stats_blockers (lower(repo), day, blocker);
CREATE INDEX IF NOT EXISTS stats_blockers_day ON stats_blockers (day);

-- A merged pull request that broke main: from when main failed to when it
-- passed again. Kept 90 days after main was fixed.
CREATE TABLE IF NOT EXISTS stats_breaks (
    repo         text NOT NULL,
    pr           integer NOT NULL,
    merge_commit text NOT NULL DEFAULT '',
    failing_from timestamptz NOT NULL,
    failing_to   timestamptz            -- NULL while main still fails
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_breaks_key ON stats_breaks (lower(repo), pr);
CREATE INDEX IF NOT EXISTS stats_breaks_from ON stats_breaks (failing_from);

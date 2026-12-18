-- Flow facts per repository and UTC day (#6464; docs/design/stats/README.md,
-- "Flow suggestions (amendment, 2026-12-12)"): the daily roll-up of the
-- recorded folder_wait, train_formed, train_skipped, deployed and
-- test_queued events, saved by the stats worker on each refresh so the
-- flow suggestions read saved numbers, never the code host. One row per
-- repository and day; rows older than 90 days go on the repository's next
-- save.
--   folder_waits         waits that started on the day (another pull
--                        request in the same folder went first)
--   folder_wait_seconds  their whole length, in seconds
--   folder_wait_longest  the longest of them, in seconds
--   folders              waits by folder, {"internal/web": 3}, at most 20
--   trains_formed        merge trains that formed
--   train_skipped        hours a train could have formed and didn't, by
--                        reason code, {"up_to_date": 2}
--   deploys              default-branch commits deployed
--   test_runs_queued     test runs whose first job started on the day
--   queued_seconds       how long they waited for a test machine, in all
--   queued_longest       the longest of those waits, in seconds
CREATE TABLE IF NOT EXISTS flow_facts_daily (
    repo                text             NOT NULL, -- lower-case owner/name
    day                 date             NOT NULL, -- UTC
    name                text             NOT NULL, -- owner/name as spelled
    folder_waits        integer          NOT NULL DEFAULT 0,
    folder_wait_seconds double precision NOT NULL DEFAULT 0,
    folder_wait_longest double precision NOT NULL DEFAULT 0,
    folders             jsonb            NOT NULL DEFAULT '{}',
    trains_formed       integer          NOT NULL DEFAULT 0,
    train_skipped       jsonb            NOT NULL DEFAULT '{}',
    deploys             integer          NOT NULL DEFAULT 0,
    test_runs_queued    integer          NOT NULL DEFAULT 0,
    queued_seconds      double precision NOT NULL DEFAULT 0,
    queued_longest      double precision NOT NULL DEFAULT 0,
    updated_at          timestamptz      NOT NULL,
    PRIMARY KEY (repo, day)
);

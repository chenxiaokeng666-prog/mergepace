-- The per agent numbers (docs/design/stats/README.md, "Per agent", build
-- step 18, #2581).
--
-- stats_daily's rows with agent set gain what the Agents table shows:
-- pull requests (by the day they opened), merged (by the day they merged),
-- reviews made through Mergepace, and runs, those that did nothing and
-- those that never checked in. changes_asked, time_to_merge, tasks_taken,
-- tasks_given_back, reviewer_runs and reviewer_gap_seconds already have
-- columns.
--
-- account is true on a row kept under the code host account that opened
-- pull requests nobody asked Mergepace about ("Not through Mergepace").
-- Agent names and accounts are never mixed, so it is part of the key: an
-- account spelled like an agent's name gets its own row. Every existing
-- row has account false, so the new key holds for them; the table is kept
-- 90 days, so rebuilding its key here, in the migration's transaction, is
-- quick.
--
-- During a rolling deploy, a server copy still on the old version fails
-- to save stats (its upserts name the old key, which is gone; its worker
-- tries again on the next tick). Its pages already skip rows with agent
-- set, so the new per agent rows only count against its row limit there.
-- Both end when that copy is replaced.
ALTER TABLE stats_daily ADD COLUMN IF NOT EXISTS account boolean NOT NULL DEFAULT false;
ALTER TABLE stats_daily ADD COLUMN IF NOT EXISTS prs integer NOT NULL DEFAULT 0;
ALTER TABLE stats_daily ADD COLUMN IF NOT EXISTS merged integer NOT NULL DEFAULT 0;
ALTER TABLE stats_daily ADD COLUMN IF NOT EXISTS reviews integer NOT NULL DEFAULT 0;
ALTER TABLE stats_daily ADD COLUMN IF NOT EXISTS runs integer NOT NULL DEFAULT 0;
ALTER TABLE stats_daily ADD COLUMN IF NOT EXISTS runs_idle integer NOT NULL DEFAULT 0;
ALTER TABLE stats_daily ADD COLUMN IF NOT EXISTS runs_silent integer NOT NULL DEFAULT 0;
DROP INDEX IF EXISTS stats_daily_key;
CREATE UNIQUE INDEX IF NOT EXISTS stats_daily_agent_key ON stats_daily (lower(repo), day, agent, account);

-- Reviews made on the code host, per account and UTC day. They carry an
-- account, not an agent name, so they never go into an agent's row: the
-- Agents table shows them on a line of their own. Kept 90 days, like
-- stats_daily.
CREATE TABLE IF NOT EXISTS stats_host_reviews (
    repo          text NOT NULL,
    day           date NOT NULL,
    account       text NOT NULL,              -- lower case
    approved      integer NOT NULL DEFAULT 0,
    changes_asked integer NOT NULL DEFAULT 0,
    computed_at   timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS stats_host_reviews_key ON stats_host_reviews (lower(repo), day, account);
CREATE INDEX IF NOT EXISTS stats_host_reviews_day ON stats_host_reviews (day);

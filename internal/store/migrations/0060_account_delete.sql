-- mergepace: no transaction
-- "Delete my account" (#1905; trust design, section 13): DeleteAccount finds
-- a person's rows by their account ID or login, so it doesn't read every
-- row of the large tables. Built CONCURRENTLY because events and
-- usage_reports are large and keep being written, so this file runs outside
-- a transaction, one statement at a time, and every statement must be safe
-- to run again. A build that failed half way leaves an invalid index
-- behind: drop it first.
DROP INDEX CONCURRENTLY IF EXISTS launchers_created_by;
CREATE INDEX CONCURRENTLY IF NOT EXISTS launchers_created_by ON launchers (lower(created_by)) WHERE created_by <> '';
DROP INDEX CONCURRENTLY IF EXISTS agent_tokens_maker;
CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_tokens_maker ON agent_tokens (maker_id) WHERE maker_id <> 0;
DROP INDEX CONCURRENTLY IF EXISTS agent_tokens_cancelled_by_id;
CREATE INDEX CONCURRENTLY IF NOT EXISTS agent_tokens_cancelled_by_id ON agent_tokens (cancelled_by_id) WHERE cancelled_by_id <> 0;
DROP INDEX CONCURRENTLY IF EXISTS usage_reports_login;
CREATE INDEX CONCURRENTLY IF NOT EXISTS usage_reports_login ON usage_reports (lower(login)) WHERE login <> '';
-- Events whose agent is a person who pressed a button on a page (the kinds
-- in store.pageEventKinds, in the same order).
DROP INDEX CONCURRENTLY IF EXISTS events_page_agent;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_page_agent ON events (lower(agent))
	WHERE kind IN ('launcher_added', 'launcher_removed', 'launcher_paused', 'launcher_resumed', 'launcher_tier_changed', 'launch_budget_changed', 'launch_paused', 'launch_resumed', 'worker_key_made', 'worker_key_twice', 'paused_everything', 'resumed_everything', 'pause_until_changed', 'agent_paused', 'agent_resumed', 'mode_changed', 'agent_merged_in_hand_out', 'token_cancelled_all', 'usage_report_ignored', 'ci_fixed');

-- mergepace: no transaction
-- Whether an event names a person's login in agent is kept on the row
-- (#2592): Mergepace sets by_person on insert from events.ByPerson, the one
-- list of such kinds, and "Delete my account" finds a person's events by it.
-- So a new kind that names a person needs no migration, and this index
-- replaces events_page_agent, which listed the kinds (0060 to 0105).
-- Built CONCURRENTLY because events is large and keeps being written, so
-- this file runs outside a transaction, one statement at a time, and every
-- statement must be safe to run again.
ALTER TABLE events ADD COLUMN IF NOT EXISTS by_person boolean NOT NULL DEFAULT false;
-- A copy of Mergepace from before this file (during a rolling deploy) writes
-- no by_person. The trigger sets it for the kinds such a copy writes with a
-- person's login (the kinds events_page_agent listed, and setting_changed),
-- so "Delete my account" still finds those rows. The list here never needs
-- to grow: newer copies set by_person themselves. It is made before the
-- backfill below, so no row written in between is missed.
CREATE OR REPLACE FUNCTION events_by_person_before() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN NEW.by_person := true; RETURN NEW; END';
CREATE OR REPLACE TRIGGER events_by_person_before BEFORE INSERT ON events FOR EACH ROW
	WHEN (NOT NEW.by_person AND NEW.kind IN ('launcher_added', 'launcher_removed', 'launcher_paused', 'launcher_resumed', 'launcher_tier_changed', 'launcher_roles_changed', 'launch_budget_changed', 'launch_paused', 'launch_resumed', 'worker_key_made', 'worker_key_twice', 'paused_everything', 'resumed_everything', 'pause_until_changed', 'agent_paused', 'agent_resumed', 'mode_changed', 'agent_merged_in_hand_out', 'token_cancelled_all', 'usage_report_ignored', 'ci_fixed', 'integration_added', 'integration_changed', 'integration_removed', 'integration_secret_set', 'integration_secret_removed', 'integration_tested', 'run_stopped', 'launcher_tested', 'setting_changed'))
	EXECUTE FUNCTION events_by_person_before();
-- Today's rows of those kinds.
UPDATE events SET by_person = true WHERE NOT by_person
	AND kind IN ('launcher_added', 'launcher_removed', 'launcher_paused', 'launcher_resumed', 'launcher_tier_changed', 'launcher_roles_changed', 'launch_budget_changed', 'launch_paused', 'launch_resumed', 'worker_key_made', 'worker_key_twice', 'paused_everything', 'resumed_everything', 'pause_until_changed', 'agent_paused', 'agent_resumed', 'mode_changed', 'agent_merged_in_hand_out', 'token_cancelled_all', 'usage_report_ignored', 'ci_fixed', 'integration_added', 'integration_changed', 'integration_removed', 'integration_secret_set', 'integration_secret_removed', 'integration_tested', 'run_stopped', 'launcher_tested', 'setting_changed');
-- A build that failed half way leaves an invalid index behind: drop it first.
DROP INDEX CONCURRENTLY IF EXISTS events_by_person;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_by_person ON events (lower(agent)) WHERE by_person;
DROP INDEX CONCURRENTLY IF EXISTS events_page_agent;

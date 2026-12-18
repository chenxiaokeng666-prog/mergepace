-- mergepace: no transaction
-- Changing a repository's integrations (#346) logs integration_added,
-- integration_changed, integration_removed, integration_secret_set,
-- integration_secret_removed and integration_tested with the login of the
-- admin who did it. They are page events like the others, so the index of
-- events whose agent is a person (the kinds in store.pageEventKinds, in
-- the same order) lists them too.
DROP INDEX CONCURRENTLY IF EXISTS events_page_agent;
CREATE INDEX CONCURRENTLY IF NOT EXISTS events_page_agent ON events (lower(agent))
	WHERE kind IN ('launcher_added', 'launcher_removed', 'launcher_paused', 'launcher_resumed', 'launcher_tier_changed', 'launcher_roles_changed', 'launch_budget_changed', 'launch_paused', 'launch_resumed', 'worker_key_made', 'worker_key_twice', 'paused_everything', 'resumed_everything', 'pause_until_changed', 'agent_paused', 'agent_resumed', 'mode_changed', 'agent_merged_in_hand_out', 'token_cancelled_all', 'usage_report_ignored', 'ci_fixed', 'integration_added', 'integration_changed', 'integration_removed', 'integration_secret_set', 'integration_secret_removed', 'integration_tested');

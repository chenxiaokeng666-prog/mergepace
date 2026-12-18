-- When the code host's API limit resets, for a usage report with end
-- code_host_limit (#573): the dispatcher holds that run's launcher until
-- then (usage.Report.CodeHostLimitUntil). NULL for every other report and
-- for one sent without it (then the launcher waits usage.CodeHostWait). A
-- new nullable column, so older copies are unaffected; reads by repository
-- and time use usage_reports_repo_at.
ALTER TABLE usage_reports ADD COLUMN IF NOT EXISTS resets_at timestamptz;

-- Repeated findings (#2783): a pattern goes to the next planner start that
-- receives it, counted from when Mergepace saved the review, not when the
-- review was written (a review saved after a start called in would be
-- missed otherwise).
--   * review_findings.saved is when the row was saved; older rows keep
--     their review's time;
--   * review_findings_given is what each planner start received when it
--     called in: per pattern, the newest saved time it covered. Only
--     these starts count as given; rows go once saved is 14 days old.
ALTER TABLE review_findings ADD COLUMN IF NOT EXISTS saved timestamptz;
UPDATE review_findings SET saved = at WHERE saved IS NULL;
ALTER TABLE review_findings ALTER COLUMN saved SET NOT NULL;

CREATE TABLE IF NOT EXISTS review_findings_given (
	repo     text NOT NULL,
	pattern  text NOT NULL,
	start_id text NOT NULL,
	start_at timestamptz NOT NULL,
	saved    timestamptz NOT NULL,
	PRIMARY KEY (repo, pattern, start_id)
);
CREATE INDEX IF NOT EXISTS review_findings_given_old ON review_findings_given (saved);

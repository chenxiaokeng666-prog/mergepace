-- When each repository's security alerts last changed, as a count of the
-- alert webhooks seen: a webhook reaches one server copy, and every copy
-- keeps its last read of the open alerts only while this count is the one
-- it read with, so a copy that didn't get the delivery reads again on its
-- next merge decision. Keyed as ci_runs: the repository in lower case and
-- the git host's address; "Delete this organization's data" deletes them
-- by repository. Nothing from the delivery is kept.
CREATE TABLE IF NOT EXISTS alert_marks (
	host       text NOT NULL,
	repo       text NOT NULL,
	gen        bigint NOT NULL,
	changed_at timestamptz NOT NULL,
	PRIMARY KEY (repo, host)
);

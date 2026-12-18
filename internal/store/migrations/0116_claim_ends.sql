-- Why a claim ended while its agent may still be working on it (#2752):
-- its task was closed (task_closed), the pull request doing it was merged
-- (pr_merged) or closed (pr_closed), or another session took it over
-- (taken_over). Written in the transaction that ends the claim, one row per
-- claim, keyed by the claim's ID, so the agent's next renew_claim or
-- can_merge on any server copy answers stop with the reason instead of "no
-- such claim". A row lasts until a few minutes after the claim itself would
-- have ended (expires) and is deleted with the claims that ran out, so the
-- table stays as small as the claims. holder is who made the claim (never
-- sent).
CREATE TABLE IF NOT EXISTS claim_ends (
	id       text PRIMARY KEY,
	repo     text NOT NULL,
	agent    text NOT NULL,
	task     text NOT NULL,
	holder   text NOT NULL DEFAULT '',
	reason   text NOT NULL,
	ended_at timestamptz NOT NULL,
	expires  timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS claim_ends_repo ON claim_ends (lower(repo), expires);
CREATE INDEX IF NOT EXISTS claim_ends_expires ON claim_ends (expires);

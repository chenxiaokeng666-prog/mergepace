-- The reviewer-checked principles' answers on a pull request's head
-- (#5528; docs/design/projects, "Principles: rules that are checked",
-- "Reviewer checks" and "Send back"): one row per repository, pull
-- request and head, with the version of the reviewer-checked principles in
-- force they were read under, so a restart or another server copy offers
-- Let it merge for a Block-merge principle a review failed, and sends a
-- builder back for a Send-back one, without reading the reviews again.
-- Each answer is a principle id, its result and a short reason (who failed
-- it and their reason, outside text shown as such). Only the newest head of
-- a pull request is kept, capped per repository like principle_results.
CREATE TABLE IF NOT EXISTS principle_review_answers (
	repo       text NOT NULL,
	pr         integer NOT NULL,
	head       text NOT NULL,
	principles text NOT NULL,
	results    jsonb NOT NULL DEFAULT '[]',
	saved_at   timestamptz NOT NULL,
	PRIMARY KEY (repo, pr, head)
);
CREATE INDEX IF NOT EXISTS principle_review_answers_saved ON principle_review_answers (repo, saved_at);

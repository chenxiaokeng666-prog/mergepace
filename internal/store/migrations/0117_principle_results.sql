-- The rule-checked principles' results on a pull request's head (#3491;
-- docs/design/projects, "Principles: rules that are checked", "Results
-- only are kept"): one row per repository, pull request and head, with the
-- version of the principles in force they were decided under, so a restart
-- or another server copy shows them on the merge rules check without
-- reading the head's changes again. Each result is a principle id, its
-- result, a short reason, and the file and line it points at: never the
-- diff or an added line's text (a matched line may hold a secret).
CREATE TABLE IF NOT EXISTS principle_results (
	repo       text NOT NULL,
	pr         integer NOT NULL,
	head       text NOT NULL,
	principles text NOT NULL,
	results    jsonb NOT NULL DEFAULT '[]',
	saved_at   timestamptz NOT NULL,
	PRIMARY KEY (repo, pr, head)
);
CREATE INDEX IF NOT EXISTS principle_results_saved ON principle_results (repo, saved_at);

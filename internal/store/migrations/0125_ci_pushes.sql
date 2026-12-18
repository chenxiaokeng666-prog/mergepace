-- The last push to each repository branch (#3895): its new head and when
-- it arrived, so every server copy and a restart know of a push one copy
-- was told of, and read main's runs from the git host when no run event
-- follows it. One row per repository branch, dropped once a run for that
-- head is kept (ci_runs). Keyed as ci_runs: the repository in lower case
-- and the git host's address; "Delete this organization's data" deletes
-- them by repository. Only the head's SHA is kept, never text from the
-- delivery.
CREATE TABLE IF NOT EXISTS ci_pushes (
	host      text NOT NULL,
	repo      text NOT NULL,
	branch    text NOT NULL,
	sha       text NOT NULL,
	pushed_at timestamptz NOT NULL,
	PRIMARY KEY (repo, host, branch)
);

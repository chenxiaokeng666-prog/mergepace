-- "Add agents › CI" (#259): the launcher an admin asked Mergepace to add
-- once the workflow file it offered and the .mergepace.yml line have both
-- landed on the default branch (UI design "Setup in the fewest steps",
-- section 4, "CI agents in one pull request"; planner's option A). One row
-- per repository: the newest offer replaces an older one. failed says why
-- it couldn't be added by itself; Setup then shows "Add the launcher".
CREATE TABLE IF NOT EXISTS ci_launcher_offers (
	repo       text NOT NULL,
	repo_host  text NOT NULL DEFAULT '',
	repo_id    text NOT NULL DEFAULT '',
	login      text NOT NULL DEFAULT '',
	account_id bigint NOT NULL DEFAULT 0,
	workflow   text NOT NULL,
	file_sha   text NOT NULL,
	roles      text[] NOT NULL,
	tiers      text[] NOT NULL,
	created_at timestamptz NOT NULL,
	failed     text NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS ci_launcher_offers_repo ON ci_launcher_offers (lower(repo));

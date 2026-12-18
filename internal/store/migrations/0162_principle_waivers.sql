-- "Let it merge" on a failing principle (#3741; docs/design/projects,
-- "Principles: rules that are checked", Send back): an admin of the level
-- that set a Block-merge or Send-back principle lets one head of one pull
-- request merge although that principle fails on it. One row per
-- repository (lower case), pull request, head (lower case) and principle
-- id, with who gave it (login and account ID, 0 without sign-in) and when,
-- so every server copy and a restart see the same waivers. A newer head is
-- checked again: a waiver never covers another head. Capped per repository
-- (store.maxPrincipleWaiverRows); a dropped waiver only makes the head
-- blocked again (fail closed).
CREATE TABLE IF NOT EXISTS principle_waivers (
	repo      text NOT NULL,
	pr        integer NOT NULL,
	head      text NOT NULL,
	principle text NOT NULL,
	by_login  text NOT NULL DEFAULT '',
	by_id     bigint NOT NULL DEFAULT 0,
	at        timestamptz NOT NULL,
	PRIMARY KEY (repo, pr, head, principle)
);
CREATE INDEX IF NOT EXISTS principle_waivers_at ON principle_waivers (repo, at);

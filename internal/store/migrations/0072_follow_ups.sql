-- Follow-ups collected (#2403; docs/design/launch/README.md, "A ready-made
-- team" part 3): each item of a "Follow-ups (not blocking)" section, read
-- from a verdict comment of an account with write access or from an
-- agent's pull request description, is one row. The text is outside text:
-- stored and shown as data only, never followed.
--   * repo in lower case; key is a hash of the item's text, so the same
--     item twice on one pull request is one row;
--   * state is open until the planner marks it filed or skipped (handled);
--     handled rows are kept 90 days, then deleted;
--   * at most 1,000 open rows per repository: the oldest are marked
--     dropped (kept like handled rows, so the same item isn't added
--     again) and counted in follow_up_drops.
CREATE TABLE IF NOT EXISTS follow_ups (
	id      bigserial PRIMARY KEY,
	repo    text NOT NULL,
	pr      integer NOT NULL,
	key     text NOT NULL,
	text    text NOT NULL,
	path    text NOT NULL DEFAULT '',
	line    integer NOT NULL DEFAULT 0,
	created timestamptz NOT NULL,
	state   text NOT NULL DEFAULT 'open',
	handled timestamptz,
	UNIQUE (repo, pr, key)
);
CREATE INDEX IF NOT EXISTS follow_ups_open ON follow_ups (repo, created, id) WHERE state = 'open';
CREATE INDEX IF NOT EXISTS follow_ups_handled ON follow_ups (handled) WHERE handled IS NOT NULL;

CREATE TABLE IF NOT EXISTS follow_up_drops (
	repo    text PRIMARY KEY,
	dropped bigint NOT NULL DEFAULT 0
);

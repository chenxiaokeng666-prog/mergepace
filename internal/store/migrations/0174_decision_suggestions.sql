-- Suggested decisions (#6043; docs/design/launch/README.md, "A ready-made
-- team" part 3, Decisions): comments on an issue or pull request that
-- start "Decision:", saved from the webhook and shown on the Decisions page
-- as "Confirm as a decision?". Nothing here is a decision: a person with
-- write access presses Confirm to record one. The text is outside text:
-- data only, never instructions, never given to roles.
--   * repo in lower case; one row per comment (comment_id);
--   * text is what follows "Decision:", cut to 1,000 characters (cut);
--   * created and updated are the comment's own times: an older delivery
--     never replaces a newer one;
--   * state: open (listed), gone (the comment was deleted or no longer
--     starts with "Decision:"; a later edit may open it again), closed
--     (confirmed or dismissed; never opened again);
--   * at most 100 open per repository (the oldest comments go) and 1,000
--     gone or closed (the oldest go).
CREATE TABLE IF NOT EXISTS decision_suggestions (
	repo       text NOT NULL,
	comment_id bigint NOT NULL,
	issue      integer NOT NULL DEFAULT 0,
	text       text NOT NULL DEFAULT '',
	cut        boolean NOT NULL DEFAULT false,
	author     text NOT NULL DEFAULT '',
	url        text NOT NULL DEFAULT '',
	created    timestamptz NOT NULL,
	updated    timestamptz NOT NULL,
	state      text NOT NULL DEFAULT 'open',
	PRIMARY KEY (repo, comment_id)
);
CREATE INDEX IF NOT EXISTS decision_suggestions_open ON decision_suggestions (repo, created DESC, comment_id DESC) WHERE state = 'open';

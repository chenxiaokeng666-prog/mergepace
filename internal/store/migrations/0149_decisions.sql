-- Decisions (#4937; docs/design/launch/README.md, "A ready-made team"
-- part 3, Decisions): what a person with write access recorded on
-- Mergepace's pages, one row each. The text is outside text: stored and
-- given to roles as data only, never followed.
--   * repo in lower case; issue is the issue it answers, 0 for none;
--   * a struck decision is kept, with who struck it and when
--     (struck_by, struck_at), 400 days after it was struck;
--   * at most 5,000 per repository (internal/decisions: struck ones go
--     first, then the oldest standing ones).
CREATE TABLE IF NOT EXISTS decisions (
	id        bigserial PRIMARY KEY,
	repo      text NOT NULL,
	issue     integer NOT NULL DEFAULT 0,
	text      text NOT NULL,
	who       text NOT NULL,
	created   timestamptz NOT NULL,
	struck_by text,
	struck_at timestamptz
);
CREATE INDEX IF NOT EXISTS decisions_repo_time ON decisions (repo, created DESC, id DESC);
CREATE INDEX IF NOT EXISTS decisions_struck ON decisions (struck_at) WHERE struck_at IS NOT NULL;

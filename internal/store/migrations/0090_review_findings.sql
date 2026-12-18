-- Repeated findings (#868; docs/design/launch/README.md, "A ready-made
-- team" part 3, "Repeated findings become rules"): the file patterns that
-- the blocking findings of a writer's "Review on <SHA>: Request changes"
-- comment name (path:line items above "Follow-ups (not blocking)"), each
-- the finding's folder and extension (internal/web/*.go). Only what
-- counting needs: no text.
--   * repo in lower case; review is a key for the comment (a hash of its
--     author and time), so each review counts once per pattern;
--   * at is when the review was written; rows go after 14 days, and at
--     most the newest 1,000 are kept per repository.
CREATE TABLE IF NOT EXISTS review_findings (
	repo    text NOT NULL,
	pr      integer NOT NULL,
	review  text NOT NULL,
	pattern text NOT NULL,
	at      timestamptz NOT NULL,
	PRIMARY KEY (repo, review, pattern)
);
CREATE INDEX IF NOT EXISTS review_findings_at ON review_findings (repo, at);
CREATE INDEX IF NOT EXISTS review_findings_old ON review_findings (at);

-- Each person's last visit to a repository's Today page (#3273;
-- internal/web, sincelast.go): "Since you were last here" lists the
-- changes made after since_at. seen_at is the latest page load; a load
-- more than a short gap after it starts a new visit, which moves since_at
-- to the old seen_at, so a reload within a visit keeps the same list. One
-- row per person (their GitHub account ID, which a rename doesn't change)
-- and repository (lower case); every server copy reads and writes the same
-- row. Rows not seen for 90 days are deleted (store.LastVisitKeep).
CREATE TABLE IF NOT EXISTS last_visits (
	repo      text NOT NULL,
	person_id bigint NOT NULL,
	since_at  timestamptz,
	seen_at   timestamptz NOT NULL,
	PRIMARY KEY (repo, person_id)
);
CREATE INDEX IF NOT EXISTS last_visits_seen ON last_visits (seen_at);

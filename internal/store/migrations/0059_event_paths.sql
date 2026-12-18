-- The files each claim covered (#1634): claim_granted events keep the
-- claim's paths (at most 200; a claim with more keeps "**", every file), so
-- a pull request's builders are found by the files it changes, not only by
-- the text its builder writes. Claims saved before have none ('{}') and
-- count as covering every file (fail closed). Reads use the existing
-- events_repo_at index (a repository's events by time), so no new index.
ALTER TABLE events ADD COLUMN IF NOT EXISTS paths text[] NOT NULL DEFAULT '{}';

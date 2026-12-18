-- Notifications and followed pull requests (#858; docs/design/launch, "A
-- ready-made team", part 3). People are their GitHub account ID (logins can
-- be renamed). A notification is kept once per person and key (the same
-- change from a second server copy or after a restart adds nothing), at
-- most 500 per person, for 30 days.
CREATE TABLE IF NOT EXISTS notifications (
    id     bigserial PRIMARY KEY,
    person bigint NOT NULL,
    repo   text NOT NULL,
    pr     integer NOT NULL DEFAULT 0,
    kind   text NOT NULL,
    text   text NOT NULL,
    link   text NOT NULL DEFAULT '',
    key    text NOT NULL,
    at     timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS notifications_key ON notifications (person, lower(repo), key);
CREATE INDEX IF NOT EXISTS notifications_person_at ON notifications (person, at DESC, id DESC);
CREATE INDEX IF NOT EXISTS notifications_at ON notifications (at);
-- When each person last opened their list.
CREATE TABLE IF NOT EXISTS notification_reads (
    person     bigint PRIMARY KEY,
    read_until timestamptz NOT NULL
);
-- Followed pull requests: at most 50 running per person; each ends at
-- merge or close, or at ends (7 days after it started).
CREATE TABLE IF NOT EXISTS pr_follows (
    person bigint NOT NULL,
    login  text NOT NULL,
    repo   text NOT NULL,
    pr     integer NOT NULL,
    since  timestamptz NOT NULL,
    ends   timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS pr_follows_key ON pr_follows (person, lower(repo), pr);
CREATE INDEX IF NOT EXISTS pr_follows_repo ON pr_follows (lower(repo), pr, ends);
CREATE INDEX IF NOT EXISTS pr_follows_ends ON pr_follows (ends);
-- Signed-in people who opened a repository's pages, with their access then:
-- alerts go to those with write access seen in the last 30 days, about
-- what happened after they first opened it (first_seen).
CREATE TABLE IF NOT EXISTS repo_viewers (
    person bigint NOT NULL,
    login  text NOT NULL,
    repo   text NOT NULL,
    access text NOT NULL,
    seen   timestamptz NOT NULL,
    first_seen timestamptz NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS repo_viewers_key ON repo_viewers (person, lower(repo));
CREATE INDEX IF NOT EXISTS repo_viewers_repo ON repo_viewers (lower(repo), seen);
CREATE INDEX IF NOT EXISTS repo_viewers_seen ON repo_viewers (seen);

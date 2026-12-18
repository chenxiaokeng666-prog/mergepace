-- Claims live here, not in each server copy's memory (#916): every grant,
-- renewal, release, takeover and expiry is a write of its own, under a
-- per-repository advisory lock. Old rows were a backup written every few
-- minutes; they are dropped (testing: no backfill).
DROP TABLE IF EXISTS leases;
CREATE TABLE leases (
    id        text PRIMARY KEY,
    repo      text NOT NULL,
    agent     text NOT NULL,
    task      text NOT NULL,
    paths     jsonb NOT NULL DEFAULT '[]',
    granted   timestamptz NOT NULL,
    expires   timestamptz NOT NULL,
    holder    text NOT NULL DEFAULT '',
    last_seen timestamptz,
    renewed   timestamptz
);
CREATE INDEX leases_repo ON leases (lower(repo));
CREATE INDEX leases_expires ON leases (expires);

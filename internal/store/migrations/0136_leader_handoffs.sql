-- Work a server copy passes to the copy that leads a repository (#3953):
-- every decision for a repository is made on its leader, so a copy that
-- doesn't lead it saves here what it was given, and the leader takes it
-- (each row once: it is deleted as it is taken). kind is "webhook" (a
-- verified delivery, its event name, delivery ID and body) or "check" (a
-- merge rules check of pull request pr; event when it came from an event,
-- force when its result must be posted even if unchanged). Rows are kept
-- at most an hour (an older delivery is too old to act on), so the table
-- stays small.
CREATE TABLE IF NOT EXISTS leader_handoffs (
    id         bigserial   PRIMARY KEY,
    repo       text        NOT NULL, -- lower-case owner/name
    name       text        NOT NULL, -- owner/name as it was given
    kind       text        NOT NULL,
    event      text        NOT NULL DEFAULT '',
    delivery   text        NOT NULL DEFAULT '',
    body       bytea,
    pr         integer     NOT NULL DEFAULT 0,
    from_event boolean     NOT NULL DEFAULT false,
    force      boolean     NOT NULL DEFAULT false,
    tries      integer     NOT NULL DEFAULT 0,
    created_at timestamptz NOT NULL,
    not_before timestamptz NOT NULL
);

CREATE INDEX IF NOT EXISTS leader_handoffs_repo ON leader_handoffs (repo, id);
CREATE INDEX IF NOT EXISTS leader_handoffs_created ON leader_handoffs (created_at);

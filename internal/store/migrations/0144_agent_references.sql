-- References: documents the rules for agents point to (#4540;
-- docs/design/projects/README.md, "References: documents the rules point
-- to"). One row per reference a level lists: the server's
-- (agent_references in .mergepace.yml: level 'server', repo '') and each
-- repository's (its settings' agent_references: level 'repository', repo
-- its name in lower case). org is what the 10 MB cap counts against: the
-- repository's owner in lower case, '' for the server level. The title is
-- typed by a person, never read from the source; added_by is the account
-- ID of whoever added it ('' for the server's file).
--
-- pin and pinned_text are what agents are served; held_pin and held_text a
-- newer version waiting for a person to accept it; size is the bytes of
-- both, which count against the cap. next_read is when it is read again
-- (NULL: only when its source says it changed); reads of one reference run
-- under an advisory lock on its id, so two server copies never read or move
-- it at once (store.DB.ReadReference).
CREATE TABLE IF NOT EXISTS agent_references (
    id          bigserial PRIMARY KEY,
    level       text NOT NULL,
    repo        text NOT NULL DEFAULT '',
    org         text NOT NULL DEFAULT '',
    position    integer NOT NULL DEFAULT 0,
    source      text NOT NULL,
    address     text NOT NULL,
    title       text NOT NULL,
    pin         text NOT NULL DEFAULT '',
    pinned_text text NOT NULL DEFAULT '',
    size        bigint NOT NULL DEFAULT 0,
    held_pin    text NOT NULL DEFAULT '',
    held_text   text NOT NULL DEFAULT '',
    last_read   timestamptz,
    next_read   timestamptz,
    state       text NOT NULL DEFAULT 'new',
    problem     text NOT NULL DEFAULT '',
    added_by    text NOT NULL DEFAULT '',
    added_at    timestamptz NOT NULL,
    UNIQUE (repo, level, source, address)
);
CREATE INDEX IF NOT EXISTS agent_references_org ON agent_references (org);
CREATE INDEX IF NOT EXISTS agent_references_next ON agent_references (next_read) WHERE next_read IS NOT NULL;

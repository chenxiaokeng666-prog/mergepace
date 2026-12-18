-- Triage notes (#5597, part 3 of #867; docs/design/launch/README.md,
-- "A ready-made team", Triage): what a triage run sent with triage_note
-- about the outside issue its start names. One row per issue of a
-- repository (a second note is refused): repo the repository (lower
-- case); issue the issue's number; summary a short neutral summary (at
-- most 2,000 characters), outside text kept as data, never instructions;
-- kind the guess at its kind (bug, feature, question or duplicate) and
-- duplicate_of the issue it may duplicate (0 unless kind is duplicate);
-- files the files it may touch; start_id the triage start that sent it;
-- at when it was saved; dismissed_at when a person dismissed it (null
-- until then). Capped per repository (store.TriageNotesMax): past it the
-- oldest go. A note isn't a secret, so nothing is sealed.
CREATE TABLE IF NOT EXISTS triage_notes (
    repo         text        NOT NULL,
    issue        integer     NOT NULL,
    summary      text        NOT NULL,
    kind         text        NOT NULL,
    duplicate_of integer     NOT NULL DEFAULT 0,
    files        text[]      NOT NULL DEFAULT '{}',
    start_id     text        NOT NULL DEFAULT '',
    at           timestamptz NOT NULL,
    dismissed_at timestamptz,
    PRIMARY KEY (repo, issue)
);
CREATE INDEX IF NOT EXISTS triage_notes_repo_at ON triage_notes (repo, at DESC, issue DESC);

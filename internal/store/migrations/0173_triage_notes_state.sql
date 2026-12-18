-- Triage notes in Today › Needs you (#5833, part 5 of #867;
-- docs/design/launch/README.md, "A ready-made team", Triage): a note leaves
-- the list when its issue closes, gets the task label, or is dismissed.
--
-- dismissed_by is who pressed Dismiss (a GitHub login, or "" when the
-- server has no sign-in).
--
-- triage_issues is what the code host's issue events last said about an
-- issue an outside author opened (the only issues a triage note can be
-- about), saved before or after its note: repo the repository (lower
-- case); issue its number; closed whether it is closed (or deleted or
-- moved away); labelled whether it carries the task label; at the issue's
-- own updated_at from that event, so an older delivery never overwrites a
-- newer one (null: only a press of "Add the task label" set it). Capped
-- per repository (store.TriageIssuesMax): past it the least recently
-- changed go (a row only a press set is kept first). Nothing here is
-- outside text.
ALTER TABLE triage_notes ADD COLUMN IF NOT EXISTS dismissed_by text NOT NULL DEFAULT '';

CREATE TABLE IF NOT EXISTS triage_issues (
    repo     text        NOT NULL,
    issue    integer     NOT NULL,
    closed   boolean     NOT NULL DEFAULT false,
    labelled boolean     NOT NULL DEFAULT false,
    at       timestamptz,
    PRIMARY KEY (repo, issue)
);
CREATE INDEX IF NOT EXISTS triage_issues_repo_at ON triage_issues (repo, at DESC NULLS FIRST, issue DESC);

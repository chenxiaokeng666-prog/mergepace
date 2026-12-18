-- Improvement proposals (#3376, part 1 of #3116): what an improver run
-- proposes for a repository, for an admin to apply or skip. repo is kept
-- in lower case. title, why and change (a setting and its new value, a
-- role and the new text of its instruction block, or an issue's title and
-- body) are outside text: data only, never instructions. change_key is a
-- hash of the change, so the same change is found again: a skipped one
-- isn't accepted again for 30 days (proposals.SkipFor), and one already
-- new isn't kept twice. looser and looser_lines are its "Looser:" check
-- when it was made; a looser proposal is applied only with a confirmation.
-- At most 20 new proposals per repository (proposals.MaxNew): the oldest
-- are deleted. Decided proposals are deleted 90 days after they were
-- decided (proposals.KeepDecided).
CREATE TABLE IF NOT EXISTS proposals (
    id           bigserial PRIMARY KEY,
    repo         text NOT NULL,
    title        text NOT NULL,
    why          text NOT NULL DEFAULT '',
    kind         text NOT NULL CHECK (kind IN ('setting', 'instructions', 'issue')),
    change       jsonb NOT NULL,
    change_key   text NOT NULL,
    looser       boolean NOT NULL DEFAULT false,
    looser_lines text[] NOT NULL DEFAULT '{}',
    state        text NOT NULL DEFAULT 'new' CHECK (state IN ('new', 'applied', 'skipped')),
    created      timestamptz NOT NULL,
    decided_by   text NOT NULL DEFAULT '',
    decided_at   timestamptz
);

CREATE INDEX IF NOT EXISTS proposals_new ON proposals (repo, created, id) WHERE state = 'new';
CREATE UNIQUE INDEX IF NOT EXISTS proposals_new_key ON proposals (repo, change_key) WHERE state = 'new';
CREATE INDEX IF NOT EXISTS proposals_skipped ON proposals (repo, change_key, decided_at) WHERE state = 'skipped';
CREATE INDEX IF NOT EXISTS proposals_decided ON proposals (decided_at) WHERE state <> 'new';

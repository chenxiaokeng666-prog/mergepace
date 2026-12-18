-- Webhook work left for later (#4907, part 10 of #4895): in requests mode
-- a delivery does its work inside the request, and what its time budget
-- leaves, and the follow-ups due later, wait here for the due-work job
-- rather than in one server copy's memory. One row per repository and
-- key, keyed as the in-memory queue keys its work, so a newer delivery
-- replaces the one waiting (version counts the replacements, so a run
-- deletes only the row it ran). facts holds only what the work reads:
-- never a secret or a delivery's raw body.
CREATE TABLE IF NOT EXISTS webhook_work (
    repo    text        NOT NULL, -- lower-case owner/name
    key     text        NOT NULL,
    kind    text        NOT NULL,
    facts   jsonb       NOT NULL DEFAULT '{}',
    due     timestamptz NOT NULL,
    added   timestamptz NOT NULL,
    version bigint      NOT NULL DEFAULT 1,
    PRIMARY KEY (repo, key) -- repo first, for deleting an organization's rows
);
CREATE INDEX IF NOT EXISTS webhook_work_due ON webhook_work (due);
CREATE INDEX IF NOT EXISTS webhook_work_added ON webhook_work (repo, added);

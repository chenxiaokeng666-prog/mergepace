-- Whether a repository's CI runs on its merge queue's event (#4790): read
-- from the workflow files at the default branch's head, which never change
-- for that commit, so a restart or another server copy reads the answer
-- back instead of the files. One row per repository and event, for the
-- newest head checked: a new head replaces it.
CREATE TABLE IF NOT EXISTS merge_queue_facts (
    repo       text        NOT NULL, -- lower-case owner/name
    event      text        NOT NULL, -- the code host's name for the queue's event
    commit_sha text        NOT NULL, -- the head the workflow files were read at
    ci         text        NOT NULL, -- yes, no or unreadable
    read_at    timestamptz NOT NULL,
    PRIMARY KEY (repo, event)
);

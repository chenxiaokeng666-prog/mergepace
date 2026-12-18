-- The server file's orgs: (#5557; docs/design/orgs, "Server file, API
-- and MCP"). The file links code accounts by host and owner login, but a
-- link is kept by the owner's stable ID, which only the code host gives.
-- A code account the file lists that Mergepace hasn't seen yet waits here
-- as a pending link, by its login, until an installation event or a read
-- of the host Mergepace makes anyway brings its ID: then it is linked and
-- its row goes. Nothing is served or inherited through a pending link.
-- Saved, so a restart or another server copy keeps it.
CREATE TABLE IF NOT EXISTS org_pending_links (
    host        text NOT NULL,
    owner_login text NOT NULL CHECK (owner_login = lower(owner_login) AND owner_login <> ''),
    org_id      uuid NOT NULL,
    added_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (host, owner_login)
);
CREATE INDEX IF NOT EXISTS org_pending_links_org ON org_pending_links (org_id);

-- The projects the server file lists, by organization: their names and
-- repository paths (owner/name, lower case). Each is set (made, and its
-- repositories set to exactly the list) once its code accounts are
-- linked and its repositories known; a path not known yet waits here. A
-- project the file stops listing loses its row and stays a project like
-- any other.
CREATE TABLE IF NOT EXISTS org_file_projects (
    org_id uuid NOT NULL,
    name   text NOT NULL CHECK (char_length(name) BETWEEN 1 AND 60),
    repos  text[] NOT NULL DEFAULT '{}'
);
CREATE UNIQUE INDEX IF NOT EXISTS org_file_projects_name ON org_file_projects (org_id, lower(name));

-- Both go with their organization. Migration 0158 makes orgs before this
-- one everywhere but in a test that leaves the levels migrations out
-- (TestLevelsMigration), so the references are added only when orgs is
-- Mergepace's own organizations (org_links is there), as 0160 does.
DO $$
BEGIN
    IF to_regclass('org_links') IS NOT NULL THEN
        IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'org_pending_links_org_fkey') THEN
            ALTER TABLE org_pending_links ADD CONSTRAINT org_pending_links_org_fkey FOREIGN KEY (org_id) REFERENCES orgs (id) ON DELETE CASCADE;
        END IF;
        IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'org_file_projects_org_fkey') THEN
            ALTER TABLE org_file_projects ADD CONSTRAINT org_file_projects_org_fkey FOREIGN KEY (org_id) REFERENCES orgs (id) ON DELETE CASCADE;
        END IF;
    END IF;
END $$;

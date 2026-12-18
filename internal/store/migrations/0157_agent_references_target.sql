-- The repository a git reference reads, kept by its ID (#4994;
-- docs/design/projects/README.md, "Who may read what": "git references
-- are stored by the referenced repository's ID"). Set at the reference's
-- first read and never moved by a later one, so a rename, or another
-- repository taking the old name, never points it elsewhere: ref_host is
-- the code host ("github.com"), ref_repo_id the repository's ID there,
-- ref_owner_id the ID of the organization it belonged to then (the one the
-- rule allows) and ref_public whether it was public when pinned. All are
-- '' (false) until that read, and for every other source.
--
-- push_head and push_by are the push that asked for a read (its commit,
-- and who pushed it), filled by the push move (#4543).
ALTER TABLE agent_references ADD COLUMN IF NOT EXISTS ref_host text NOT NULL DEFAULT '';
ALTER TABLE agent_references ADD COLUMN IF NOT EXISTS ref_repo_id text NOT NULL DEFAULT '';
ALTER TABLE agent_references ADD COLUMN IF NOT EXISTS ref_owner_id text NOT NULL DEFAULT '';
ALTER TABLE agent_references ADD COLUMN IF NOT EXISTS ref_public boolean NOT NULL DEFAULT false;
ALTER TABLE agent_references ADD COLUMN IF NOT EXISTS push_head text NOT NULL DEFAULT '';
ALTER TABLE agent_references ADD COLUMN IF NOT EXISTS push_by text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS agent_references_target ON agent_references (ref_host, ref_repo_id) WHERE ref_repo_id <> '';

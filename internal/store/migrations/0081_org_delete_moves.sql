-- Repositories that moved out of an organization while its data was being
-- deleted (#2615): RenameRepo refuses such a move (ErrMoveOrgDeleting)
-- and notes the repository here, by its code host and ID, for that
-- deletion. The deletion's stages then leave that repository's
-- launchers, CI launcher offer, connections and settings, so the move,
-- applied once the deletion has finished, finds them. Its secrets are
-- still sealed with the deleted organization's key (gone at the keys'
-- stage, before the move was seen), so those still sealed with it can't
-- be opened; nothing recovers them.
--
-- A deletion that starts again forgets its notes (DeleteOrgBatch), and a
-- later rename of the repository that is saved drops its note
-- (RenameRepo). No foreign key to org_deletes: a batch holds its
-- deletion's row FOR UPDATE while it waits for the organization's key
-- lock, which RenameRepo holds shared while it notes the move, so the
-- key check would make the two wait for each other.
CREATE TABLE IF NOT EXISTS org_delete_moves (
	org     text NOT NULL,
	host    text NOT NULL,
	repo_id text NOT NULL,
	PRIMARY KEY (org, host, repo_id)
);
CREATE INDEX IF NOT EXISTS org_delete_moves_repo ON org_delete_moves (host, repo_id);

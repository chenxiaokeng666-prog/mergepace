-- The launcher whose start an agent's latest task call came from (#1335),
-- so pausing that agent on the Agents page also pauses its launcher's
-- starts in the repository. Only the launcher's ID. NULL: no task call
-- came from a start Mergepace knows. A new nullable column, so older
-- copies (which don't name it) are unaffected; it is bounded with the
-- agents seen.
ALTER TABLE agents_seen ADD COLUMN IF NOT EXISTS launcher_id text;

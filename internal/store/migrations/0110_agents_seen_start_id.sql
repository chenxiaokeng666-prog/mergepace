-- Each agent seen keeps the start ID its latest start called in with
-- (store.DB.NoteAgentLauncher, #1966), so the Agents page matches a run
-- Mergepace started to the agent that is it, even when the agent's name
-- carries no start ID, instead of guessing from the launcher and the time.
ALTER TABLE agents_seen ADD COLUMN IF NOT EXISTS start_id text;

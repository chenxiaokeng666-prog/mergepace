-- Who called in on a start through the connector (#486): the GitHub login
-- of the connector session whose call was the start's first call-in; ''
-- when its first call-in came through the API (a key), or none yet. Usage
-- reports for such a start come only from that login: over the connector
-- as that login, over the API through a key that login made.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS mcp_login text NOT NULL DEFAULT '';

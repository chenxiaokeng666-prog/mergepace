-- Prerequisite issues read as closed (#3696): the After: lookup
-- (internal/route, after.go) keeps each issue it read as closed with when
-- it read it, so a new server copy, or the same one after a restart, uses
-- that state while it is younger than the router's closedFor instead of
-- reading every issue again. Only closed states are kept: open and
-- unreadable ones are read again, as before. A "reopened" event deletes
-- the issue's row, so a reopened issue is never counted as done from it;
-- the writer deletes rows older than closedFor and keeps at most the
-- router's cap per repository.
CREATE TABLE IF NOT EXISTS issue_states (
	repo    text NOT NULL,
	number  integer NOT NULL,
	read_at timestamptz NOT NULL,
	PRIMARY KEY (repo, number)
);
CREATE INDEX IF NOT EXISTS issue_states_read ON issue_states (repo, read_at);

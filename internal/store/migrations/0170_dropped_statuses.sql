-- Green commit statuses a merge decision's CI read left out only because
-- the account that posted them made commits in the pull request (or is an
-- agent account), with no ci.trusted_statuses pair naming them (#5884,
-- #5963): the Setup row that offers the setting reads them. One row per
-- repository (lower case), status name and account: account is "id:<ID>"
-- when the code host gave the account's ID, else "login:<login, lower
-- case>"; login is kept as shown, for display. pr is the pull request it
-- was last seen dropped on, since when it was first saved. A row is
-- deleted when a later read finds the pair trusted, or reads that pull
-- request again and finds it no longer dropped. At most 50 rows per
-- repository: the oldest go first.
CREATE TABLE IF NOT EXISTS dropped_statuses (
    repo       text NOT NULL,
    name       text NOT NULL,
    account    text NOT NULL,
    account_id bigint NOT NULL,
    login      text NOT NULL,
    pr         integer NOT NULL,
    since      timestamptz NOT NULL,
    PRIMARY KEY (repo, name, account)
);

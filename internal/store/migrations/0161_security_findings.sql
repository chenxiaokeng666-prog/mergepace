-- Security findings (#5351, part 2 of #866; docs/design/launch/README.md,
-- "A ready-made team", Security reviewer): what a security reviewer run
-- sent with security_finding or POST /api/v1/security-findings. One row
-- per finding: id is Mergepace's own random ID; repo the repository (lower
-- case); severity low, medium, high or critical and files the files it
-- names, plain, so findings can be counted; sealed_title and
-- sealed_details the title and details, sealed with secret.Sealer (record
-- IDs "security_finding:<id>:title" and ":details"), never the text in
-- the clear; start_id the security start that sent it; at when it was
-- saved. Capped per repository (store.SecurityFindingsMax): past it the
-- oldest go.
CREATE TABLE IF NOT EXISTS security_findings (
    id             text        PRIMARY KEY,
    repo           text        NOT NULL,
    severity       text        NOT NULL,
    files          text[]      NOT NULL DEFAULT '{}',
    sealed_title   bytea       NOT NULL,
    sealed_details bytea       NOT NULL,
    start_id       text        NOT NULL DEFAULT '',
    at             timestamptz NOT NULL
);
CREATE INDEX IF NOT EXISTS security_findings_repo_at ON security_findings (repo, at DESC, id DESC);

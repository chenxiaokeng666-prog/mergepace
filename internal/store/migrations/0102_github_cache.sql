-- GitHub's answers to Mergepace's reads, kept for conditional requests
-- (#3162): the ETag and the body of a GET answer, keyed by the API
-- address, the installation the request was made with and the request
-- path, so a new server copy asks with If-None-Match and serves GitHub's
-- 304 from here. The same as each copy's memory cache, never a request
-- header (no token). The writer keeps at most 4,000 rows and 64 MiB of
-- bodies, least recently used dropped first, and deletes rows unused for
-- 24 hours.
CREATE TABLE IF NOT EXISTS github_cache (
    api text NOT NULL,
    installation text NOT NULL,
    path text NOT NULL,
    etag text NOT NULL,
    body bytea NOT NULL,
    size integer NOT NULL,
    saved timestamptz NOT NULL,
    used timestamptz NOT NULL,
    PRIMARY KEY (api, installation, path)
);

CREATE INDEX IF NOT EXISTS github_cache_used ON github_cache (used);

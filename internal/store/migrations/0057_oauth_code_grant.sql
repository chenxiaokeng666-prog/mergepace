-- The connector sign-in (grant) made from each used authorization code
-- (#1646): a code used a second time ends that grant (RFC 6749 4.1.2).
-- Spending the code and adding its grant happen in one transaction. A new
-- nullable column, so older copies (which don't name it) are unaffected,
-- and codes used before it end nothing.
ALTER TABLE oauth_codes ADD COLUMN IF NOT EXISTS grant_id text;

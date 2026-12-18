-- #2102: each "Sign out everywhere" counts up sign_outs, which makes the
-- connector's sign-out mark (store.signOutMark) exact, where the time it
-- happened could repeat. And connector sign-ins made before #2077 still
-- end 90 days after they were made, though refreshing stops at 30: they
-- end at 30 days too, so the account page shows when they really end.
ALTER TABLE accounts ADD COLUMN IF NOT EXISTS sign_outs bigint NOT NULL DEFAULT 0;
UPDATE oauth_grants SET expires = LEAST(expires, created + interval '30 days')
	WHERE expires > created + interval '30 days';

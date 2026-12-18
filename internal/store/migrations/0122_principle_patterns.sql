-- The code and test patterns each repository's code_without_tests uses
-- (#3677; internal/principles, Patterns): those in force, the test
-- patterns found since that wait for an admin to accept them (counting
-- more files as tests is looser), and what admins accepted or ignored,
-- with who and when. One row per repository (lower case), read and
-- written straight away under the repository's advisory lock, so a
-- restart or another server copy neither finds a pattern "new" again nor
-- puts one in force on its own.
CREATE TABLE IF NOT EXISTS principle_patterns (
	repo     text PRIMARY KEY,
	patterns jsonb NOT NULL,
	saved_at timestamptz NOT NULL DEFAULT now()
);

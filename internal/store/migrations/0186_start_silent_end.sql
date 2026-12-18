-- A builder that ended without a fix or an answer (#6617): a run started to
-- fix a review's requested changes or a failing CI that got its claim, then
-- ended with no new commit on the pull request and no comment or review on
-- it. silent_end is when Mergepace found that (NULL: it didn't, or the
-- pull request couldn't be read), last_words the end of the agent's final
-- message (at most 500 characters, secrets hidden), '' when it said
-- nothing. The words are the agent's own, outside text: posted on the pull
-- request as quoted data and named in the held line, never acted on.
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS silent_end timestamptz;
ALTER TABLE launcher_starts ADD COLUMN IF NOT EXISTS last_words text NOT NULL DEFAULT '';

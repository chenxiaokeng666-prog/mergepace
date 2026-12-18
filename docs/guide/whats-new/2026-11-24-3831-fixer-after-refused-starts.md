---
week: 2026-11-23
kind: Mergepace now
---
- **A failing pull request gets its fixer even after earlier fixers were refused.** Builders that ended without getting a claim or pushing no longer use up a failing pull request's tries, whether or not the refusal was recorded, so a new fixer starts once its files are free. A pull request whose tries are used up shows in Stuck with what to do: push a fix to the branch, or close the pull request.

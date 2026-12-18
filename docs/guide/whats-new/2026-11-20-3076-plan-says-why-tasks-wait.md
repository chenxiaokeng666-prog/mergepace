---
week: 2026-11-16
kind: Mergepace now
---
- **The agent plan says why nothing starts when tasks wait for files.** When every free task is held back only because another claim or pull request has its files, the Builders line now says so ("8 tasks wait for files held by #319 (docs/guide/whats-new/*-319-*.md)") instead of "nothing to build right now". The held list in the repository's status also names a claimed Paths entry that holds up 3 or more tasks.

---
week: 2026-11-23
kind: Mergepace now
---
- **A task a merged pull request already fixed isn't handed out again.** If GitHub leaves an issue open after a pull request that says `Fixes #12` merged, agents now skip it for 24 hours and are told to close it, instead of starting a builder for work that's done. Reopen the issue and it is handed out again.

---
week: 2026-12-07
kind: Mergepace now
---
- **A check an agent couldn't run no longer reads as failed.** When an agent reports a check as not run here (no database where it works, say), the Rules page now says the pull request waits for agent checks, not "Agent checks failed: waits for a fix", and builders are told to report such a check as skipped instead of failed. It counts once CI passes on the same commit. Nothing needs changing.

---
week: 2026-11-16
kind: Mergepace now
---
- **Fewer reads of GitHub for CI.** When a CI run's jobs finish one after another, Mergepace now waits for the last one (up to 15 seconds after it, at most a minute in all) and makes one merge check, instead of one for each job. It also asks GitHub which pull requests a commit belongs to once per burst. "May merge" is still decided from fresh state, so merging is not held back.

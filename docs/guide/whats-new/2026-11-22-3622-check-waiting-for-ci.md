---
week: 2026-11-16
kind: Mergepace now
---
- **A merge check never stays "Waiting for CI to finish" after CI is done.** If GitHub's message that CI finished never reaches Mergepace (during a restart, say), the "Mergepace merge rules" check is looked at again within 10 minutes, so merges and reviews go on. After a restart, open pull requests are checked again spread over a few minutes. Stuck now no longer says "CI hasn't started" once CI has started.

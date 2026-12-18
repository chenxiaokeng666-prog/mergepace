---
week: 2026-11-16
kind: Mergepace now
---
- **A reviewer that reaches a merged pull request goes on to the next one.** Only an agent that held a claim on a pull request's task, or was handed it to review, is told to end its run when the pull request is merged or closed. A reviewer going through the open pull requests that finds one merged in the meantime now skips it and keeps reviewing, so no extra reviewer run is started.

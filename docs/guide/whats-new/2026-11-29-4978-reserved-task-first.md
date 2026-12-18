---
week: 2026-11-23
kind: Mergepace now
---
- **A task that waited for a pull request goes first once the wait ends.** When a task has waited for a pull request and Mergepace keeps its file for it, the next builder is started for that task before other free tasks, the one that waited longest first. The kept file no longer sits idle while other tasks are handed out.

---
week: 2026-11-23
kind: Mergepace now
---
- **An older pull request is no longer held up by a newer one that is waiting for it.** When two pull requests change the same files and both need main merged in or a conflict fixed, the newer one now counts as waiting even if its own task's files are held. The builder started for the older one gets its files, then the newer one follows.

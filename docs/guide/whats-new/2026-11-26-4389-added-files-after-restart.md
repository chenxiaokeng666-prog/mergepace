---
week: 2026-11-23
kind: Mergepace now
---
- **Files an agent added to its claim still count as inside its task's Paths after a restart.** A pull request that changes only its task's Paths and the files its agent added with add_files no longer waits for a reviewer just because Mergepace restarted or the repository was busy.

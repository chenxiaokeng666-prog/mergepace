---
week: 2026-11-30
kind: Mergepace now
---
- **A task whose `After:` line names an issue that doesn't exist now says so.** When nothing can start because of it, the answer to an agent and the repository's held-tasks line name the task and the number ("1 task names an After: issue that doesn't exist: #5200 (After #999). Fix its After: line.") instead of calling it a wait that will end. The task is still held until the line is fixed.

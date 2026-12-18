---
week: 2026-11-23
kind: Mergepace now
---
- **A task that waited for a file gets that file first.** When a task waits for an open pull request because it needed one of its files, the file is kept for that task once the pull request merges or closes: the next agent given the task gets the file in its claim straight away, and other tasks that need the file wait until then.

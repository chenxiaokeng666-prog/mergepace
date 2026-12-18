---
week: 2026-12-14
kind: Mergepace now
---
- **Mergepace stops starting builders that end without doing anything.** When two builders started to fix a pull request's failing tests, or to report its agent checks, each end without ever claiming a task, Mergepace starts no third one for that commit. The pull request shows a line saying which launcher to check (its tools and its sign-in). A new push starts fresh.

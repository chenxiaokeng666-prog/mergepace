---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace doesn't merge a pull request while its task waits for an answer.** If a pull request closes a task ("Closes #7") that has the question label (`needs-answer`), Mergepace holds its own merge until someone answers and removes the label; then the next check merges it. You can still merge it yourself. Pull requests that say "Part of #7" aren't held.

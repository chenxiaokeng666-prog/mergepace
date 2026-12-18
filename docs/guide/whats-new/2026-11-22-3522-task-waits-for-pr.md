---
week: 2026-11-16
kind: Mergepace now
---
- **A task waits by itself for the pull request holding a file it needs.** When an agent asks to add a file another open pull request changes, Mergepace tells it the task now waits for that pull request, and gives the task to no one until that pull request merges or closes. No more `After:` lines added by hand, and no more agents started into the same busy file.

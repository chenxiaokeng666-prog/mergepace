---
week: 2026-12-07
kind: Mergepace now
---
- **The planner takes the task label off a task that keeps waiting for files.** A task skipped 5 times in 24 hours because open pull requests hold its files (or its `After:` task) loses its task label, with a comment saying which pull request holds them, and gets it back once that pull request has merged. The planner also writes `Paths:` that name the file declaring a changed field, not a whole busy directory. Change the number with `planner_skip_limit` (0 turns it off) or the "Planner skip limit" level setting; nothing needs changing. See [planner](../reference/settings-file.md#planner).

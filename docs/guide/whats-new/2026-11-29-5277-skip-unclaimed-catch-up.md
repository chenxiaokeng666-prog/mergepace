---
week: 2026-11-23
kind: Mergepace now
---
- **No wasted updates on pull requests you merge yourself.** When a pull request names no task an agent claimed, Mergepace no longer keeps merging the base branch into it, so it stops starting CI runs, and it no longer holds the "next to merge" place ahead of pull requests Mergepace will merge. It still shows under **Needs you**. Once you link a claimed task ("Part of #N"), it is brought up to date again.

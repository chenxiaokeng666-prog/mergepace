---
week: 2026-11-16
kind: Mergepace now
---
- **Lists a pull request with a merge conflict under Stuck now, also after a restart.** Before, a restart or deploy could hide it until something new happened on the pull request. And when the one builder Mergepace starts for that commit left without fixing it, Stuck now says no other will come, and to merge main into the branch yourself or close the pull request so its task is handed out again.

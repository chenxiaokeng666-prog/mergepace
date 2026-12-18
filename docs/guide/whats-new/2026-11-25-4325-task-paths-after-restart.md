---
week: 2026-11-23
kind: Mergepace now
---
- **Keeps a task's Paths after a restart.** A pull request that changes files outside its task's Paths still waits for a reviewer, and one inside them can merge on its own, even when the task has left the list or Mergepace restarted since the task was handed out. Mergepace reads the Paths from the first claim saved in the database. Without a database, a pull request for a task that has left the list still waits for a reviewer.

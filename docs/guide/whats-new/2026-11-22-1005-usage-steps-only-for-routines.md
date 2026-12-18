---
week: 2026-11-16
kind: Mergepace now
---
- **Setup no longer shows the usage steps to repositories that only use workers.** Agents started with `mergepace work` report their usage by themselves, so the "Agents report their usage" row on Setup keeps its numbers and its Test button but drops the pasted hook and settings steps when every agent of the repository is a worker. If any agent is a hosted routine, or Mergepace can't tell, the steps still show.

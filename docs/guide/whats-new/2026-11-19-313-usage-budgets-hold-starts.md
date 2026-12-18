---
week: 2026-11-16
kind: Mergepace now
---
- **Holds agent starts that wouldn't fit a usage budget.** Before Mergepace starts an agent it checks the estimate against every usage budget that applies to the repository, quiet hours and the agents' plan limit, and sets that estimate aside for the run. A start that doesn't fit waits and shows as held on the repository's page, then starts by itself when the budget frees up, quiet hours end or the plan window resets. Two repositories sharing one budget can no longer both start work that fits only once. The start text may say how much the task is estimated to use, as a hint.

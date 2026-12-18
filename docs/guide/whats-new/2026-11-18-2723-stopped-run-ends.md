---
week: 2026-11-16
kind: Mergepace now
---
- **`mergepace work` ends a run a person stopped.** When someone presses Stop this run, the worker ends that run's agent, says so once and goes on to the next task, instead of renewing the claim and logging a refusal on every tick. A claim an agent saved in the moment before the stop is given back too, and Stop this run now works even when another change to the run lands at the same moment.

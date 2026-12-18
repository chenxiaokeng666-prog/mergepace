---
week: 2026-12-07
kind: Mergepace now
---
- **A worker whose agent fails as soon as it starts stops taking tasks, and its tasks aren't set aside.** When an agent ends within 2 minutes with its task still claimed and nothing done, `mergepace work` says on the machine how it ended, its last message and any tools it was refused, then waits (5 minutes, doubling to 2 hours) before taking more work. Mergepace gives the task back to the queue without counting it against the task, and a worker key whose last two runs ended this way gets no work for an hour, with a message saying to check the agent on that machine. Runs that work for a while, or push, count as before.

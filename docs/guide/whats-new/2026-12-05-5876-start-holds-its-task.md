---
week: 2026-11-30
kind: Mergepace now
---
- **An agent Mergepace starts for new work finds its task waiting.** When Mergepace starts a builder because a task is free, it now holds that task for it for up to 10 minutes, so another agent asking first can't take it in the meantime; the started agent gets it from its first `next_task`. The usual checks still apply when it is handed out (its `After:` tasks done, its files free, the agent's tier). If one of them no longer holds, the agent is told why and gets the next free task instead. A hold that isn't used ends after the 10 minutes and the task is free again. `repo_status` still counts the starts that found no task.

---
week: 2026-11-09
kind: Mergepace now
---
- **Mergepace no longer hands out a task whose pull request was opened a moment ago.** When an agent gives its claim back, its task waits about two minutes, until Mergepace has read GitHub again and seen whether a pull request for it is open, so a second agent isn't started on the same work. An agent that asks for it meanwhile is told "Task #N's claim was just given back; try again in a couple of minutes." Other free tasks still go out at once.

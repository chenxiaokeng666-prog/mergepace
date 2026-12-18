---
week: 2026-11-23
kind: Mergepace now
---
- **No agent starts for a task that can't be handed out.** Mergepace now counts a task as free only when an agent could take it right now. Tasks waiting for your Allow, for an `After:` task, for the files of an open pull request, or just given back no longer start an agent that would find nothing to do. Today says why in one line, such as "Nothing to start: 4 tasks wait for an Allow, 5 for files of PR #4596".

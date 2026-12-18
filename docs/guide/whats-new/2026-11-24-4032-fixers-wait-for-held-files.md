---
week: 2026-11-23
kind: Mergepace now
---
- **No more builders started only to be told "Can't claim this task yet".** Before it starts a builder to fix an agent's pull request (failing CI, a conflict, main moved, changes asked, or a principle sending it back), Mergepace now asks the same questions a claim does, including whether the task waits for another open pull request. If the claim would be refused, no builder starts; `repo_status` says what the fix waits for, and one builder starts once that pull request merges or closes. A builder refused on a pull request's latest commit is no longer started again for that commit until what held it is done.

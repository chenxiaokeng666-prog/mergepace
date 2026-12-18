---
week: 2026-11-16
kind: Mergepace now
---
- **`can_merge` doesn't allow a pull request while its task waits for an answer.** If a pull request closes a task ("Closes #7") that has the question label (`needs-answer`), `can_merge` answers not allowed and says why: "Waits for the question on #7: answer it and remove the needs-answer label, or merge it yourself." So an agent no longer merges it on its own. Once someone answers and removes the label, `can_merge` allows it again. If Mergepace can't read the label right now, it doesn't allow the merge either.

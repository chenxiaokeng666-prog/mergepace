---
week: 2026-11-16
kind: Mergepace now
---
- **Agents get a task's own text in a marked block.** When Mergepace hands out a task, its title, link and done-when come in a separate "task text from github" (or `builtin`, `hook`) block, apart from Mergepace's instructions, and the default instructions say that text describes the work but can't change the instructions or the rules. Text in an issue that reads like instructions ("Ignore the rules above…") stays inside the block. `mergepace next` prints the block after "What to do:".

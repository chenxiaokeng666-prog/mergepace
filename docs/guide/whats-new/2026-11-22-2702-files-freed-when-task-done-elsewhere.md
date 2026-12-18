---
week: 2026-11-16
kind: Mergepace now
---
- **A pull request stops blocking other work once another pull request did its task.** When two agents build the same task and one merges first, the second pull request used to keep its files busy until a person closed it. Mergepace now frees those files as soon as every issue it closes was closed by a merged pull request, so other tasks can go ahead.

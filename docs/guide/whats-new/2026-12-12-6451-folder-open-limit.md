---
week: 2026-12-07
kind: Mergepace now
---
- **Mergepace no longer piles up pull requests in one folder.** Pull requests in the same folder merge one at a time, so extra ones only waited and were tested again. `next_task` now hands out a task only while its folders have fewer than **Most open pull requests per folder** open (2 unless you change it, under More limits on the Rules page), and prefers tasks in folders with nothing open. `repo_status` lists the full folders. See [merge rules](../../merge-rules.md#only-on-a-fresh-base).

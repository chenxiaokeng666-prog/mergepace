---
week: 2026-11-16
kind: Mergepace now
---
- **Runs stop at their limits.** With settings at levels in use, each run is checked at every call it makes against your most minutes per run (default 180), most usage per run and, for reviewers, most reviews per run (default 5). A run past its limit is told `run_limit` and stops: it gets no new task, its claim isn't renewed, and a reviewer finishes the review it's on and is handed no other. Reviews a reviewer takes through `can_merge` now count against your usage budgets too, and wait in quiet hours or after a plan limit. See [Limits per run](../../connector.md).

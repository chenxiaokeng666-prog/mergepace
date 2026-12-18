---
week: 2026-11-16
kind: Mergepace now
---
- **Every task an agent takes counts against your usage budgets.** Before, only the starts Mergepace made were checked. Now each task `next_task` or `claim_task` hands out sets aside its estimate first, a run's second and third task included, and agents you run yourself too. When it doesn't fit, quiet hours are on, or a run reported its plan limit nearly used, the agent is told to wait (`usage_budget`, `usage_pace`, `quiet_hours` or `plan_limit`) with when work starts again; a budget shared above the repository never shows its amounts. While a budget has under a quarter left, smaller tasks that fit go first, but a task ready for a day or more keeps its place. See [Why there's no task](../../connector.md).

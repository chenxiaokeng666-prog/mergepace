---
week: 2026-11-16
kind: You can now
---
- **Choose how many tasks an agent takes in one run.** Set **Most tasks per run** (`run_tasks`, 3 unless you set it, 1 to 20) for a repository, project or organization with `PUT /api/v1/levels/settings/run_tasks`. The builder's instructions name your number and tell it to stop after that many tasks. A fresh run costs less than a long one that carries its earlier tasks along, so set it to 1 if your agents run long. A higher number counts as looser. See [Agent tools and API](../reference/agent-tools-and-api.md#settings).

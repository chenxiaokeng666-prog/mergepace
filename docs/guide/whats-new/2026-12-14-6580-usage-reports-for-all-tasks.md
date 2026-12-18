---
week: 2026-12-14
kind: Mergepace now
---
- **Runs on Mergepace's own tasks now end properly.** A run's usage report was refused when its task was a name like `mergepace:fix-main`, so the run kept counting as running and its usage was missing from budgets and stats. Those reports are now accepted, and the worker sends a final report again without the task if the server ever refuses one.

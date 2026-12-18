---
week: 2026-11-16
kind: Mergepace now
---
- **Usage reports with times in the future are refused over the API too.** `POST /api/v1/usage` now answers with an error naming `started_at` or `ended_at` when it is more than 5 minutes ahead, as the `report_usage` tool already did, and saves nothing. A wrong clock on an agent's machine can no longer count its usage in the wrong week: send the time the run really started or ended, or leave it out.

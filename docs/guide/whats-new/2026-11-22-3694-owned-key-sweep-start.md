---
week: 2026-11-16
kind: Mergepace now
---
- **Restarting Mergepace no longer re-checks every repository-owned key at once.** The hourly check of who made each key now starts a random part of an hour after Mergepace starts, so a deploy doesn't repeat a check that ran minutes ago and ask GitHub again. A key whose maker loses admin still starts its 7-day countdown within an hour.

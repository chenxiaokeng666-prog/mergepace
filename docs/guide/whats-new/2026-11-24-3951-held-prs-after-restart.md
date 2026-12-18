---
week: 2026-11-23
kind: Mergepace now
---
- **Held pull requests aren't forgotten when Mergepace restarts.** If merging was stopped after a bad merge, the hourly cap was reached, or Mergepace missed an update from GitHub, the pull requests it held are still checked as soon as merging can go on again, even when Mergepace restarted in between. Before, they could wait until the next regular look.

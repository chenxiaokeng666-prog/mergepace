---
week: 2026-11-23
kind: Mergepace now
---
- **A failed start no longer holds a launcher back for an hour.** Mergepace tries the launcher again after 2, 5 and then 15 minutes (then hourly if it keeps failing), and a passing Test clears the wait at once. On the Team page a launcher it is holding back shows **Failing** or **Limited** instead of Connected, with when it failed, why, and when Mergepace tries it again. **Needs you** no longer says everything is connected while a waiting pull request has no launcher that can review it.

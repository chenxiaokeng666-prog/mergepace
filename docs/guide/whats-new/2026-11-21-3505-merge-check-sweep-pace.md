---
week: 2026-11-16
kind: Mergepace now
---
- **Fewer reads of GitHub for quiet repositories.** The sweep that re-checks open agent pull requests now follows each repository's own pace: every 15 minutes while it is busy, then every 30 minutes, hourly and every 3 hours as it goes quiet, and not at all after a week with nothing happening. The next event starts it again. A pull request already checked since its last event is left alone until its check is 3 hours old.

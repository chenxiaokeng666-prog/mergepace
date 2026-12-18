---
week: 2026-11-16
kind: Mergepace now
---
- **A ready pull request no longer waits 10 minutes when another merge lands first.** When GitHub answers "Base branch was modified", Mergepace tries the same commit again within seconds (up to three times) and only then leaves it to the next check.

---
week: 2026-11-23
kind: Mergepace now
---
- **A launcher that asked Mergepace to wait a few minutes (HTTP 429 with `Retry-After`) now waits only that long, even after Mergepace restarts.** Before, a restart made it wait the full hour, and the Team page said an hour. Now the Team page shows when it really starts again.

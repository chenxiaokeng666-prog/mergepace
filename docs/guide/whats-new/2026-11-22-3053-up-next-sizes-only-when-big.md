---
week: 2026-11-16
kind: Mergepace now
---
- **Up next no longer shows a size on every task.** A task shows one line only when its estimate is over your repository's Biggest task setting: "Over this repository's limit (500k tokens): split it on GitHub". The tier and estimate for each task sit behind "Details" on its row. `GET /api/v1/tasks?too_big=1` now lists the tasks over that setting.

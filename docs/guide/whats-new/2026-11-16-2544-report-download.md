---
week: 2026-11-16
kind: You can now
---
- **Download the Report's data as JSON** from the repository's Report page, for any of the last 3, 7, 14 or 30 days: `/r/{owner}/{name}/report.json?days=N`. See [Replay](../../replay.md).
- **See how often two pull requests changed the same file**: the Report counts each pair of agent pull requests that were open at once and changed a common file, once per pair, as `same_file_times`. See [Replay](../../replay.md#same-file-overlap).

---
week: 2026-11-16
kind: Mergepace now
---
- **The stats API now lists your agents.** `agents` in `GET /api/v1/stats` (and in the Report's JSON) had always been empty. It now has one row per agent for the period you ask for: tasks taken and given back, pull requests, merges, reviews, runs and the usual time to merge.

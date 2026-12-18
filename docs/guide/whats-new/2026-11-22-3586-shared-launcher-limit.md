---
week: 2026-11-16
kind: Mergepace now
---
- **A launcher shared by several repositories keeps to its hourly limit.** When repositories start agents through the same organization or project launcher at the same moment, Mergepace now lets them in one at a time, so the launcher never goes over its limit. A broken shared launcher gets one trial start at a time, and when a run of it hits the code host's API limit, it waits in every repository that uses it.

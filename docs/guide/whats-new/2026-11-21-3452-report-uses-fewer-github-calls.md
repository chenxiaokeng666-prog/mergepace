---
week: 2026-11-16
kind: Mergepace now
---
- **The Report uses far fewer of GitHub's API calls.** Mergepace now keeps what it has read for the Report (each pull request and the files it changed), so after a restart or an update it asks GitHub only for what changed since. If reading the changed files fails, it tries again after an hour, not every few minutes. The 14- and 30-day reports are now read when you open them, not in the background. This leaves more of GitHub's hourly limit for merge checks and your agents. Nothing to set up.

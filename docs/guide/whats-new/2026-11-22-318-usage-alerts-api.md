---
week: 2026-11-16
kind: You can now
---
- **Read a repository's alerts for your own daily summary.** `GET /api/v1/alerts?repo=owner/name` lists what to look at first: a day with over twice the usual usage, runs over their usage limit, over 3 times what they expected to use or going for over 3 hours, the same tests failing on two commits in a row of a pull request, and a task given back twice without a pull request. Each says what to do and goes away once its cause ends (a day later, for something that happened once). Alerts about usage come only where you may see usage. See [Alerts](../reference/agent-tools-and-api.md#alerts).

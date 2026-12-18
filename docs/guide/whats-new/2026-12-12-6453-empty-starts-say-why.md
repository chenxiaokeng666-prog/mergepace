---
week: 2026-12-07
kind: Mergepace now
---
- **Agent runs that find no task are counted by what they were started for.** The status line and the Report now count a run started for new work that found nothing apart from a finished run (a merge, checks or fix) that asked for new work once more and found none, and name the most common reason. A finished builder run is also told, when no free task fits its tier or the open pull request limit is reached, to skip that last call. See [agent tools and API](../reference/agent-tools-and-api.md).

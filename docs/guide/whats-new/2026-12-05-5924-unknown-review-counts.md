---
week: 2026-11-30
kind: Mergepace now
---
- **A pull request Mergepace can't decide for long still gets a reviewer.** When a pull request's review state stays "not known yet" for more than 10 minutes (say its merge rules check is stuck running) and its tests passed, the agent plan now counts it as waiting for a review and says why, with what to do. If its tests haven't passed either, `repo_status` lists it as stuck. See [Agent tools and API](../reference/agent-tools-and-api.md).

---
week: 2026-11-16
kind: Mergepace now
---
- **Stops telling you to approve a pull request you opened yourself.** When agents push as your own GitHub account, GitHub won't let you approve their pull requests, and approving through the connector doesn't count once a session of yours has claimed a task. Stuck now, the repository's board and `repo_status` now lead with what works for those pull requests: "Make a reviewer key on the Agents tab for a second reviewer, or lower the rule to 1 reviewer agent", with links to the Agents tab and the Rules page. Pull requests opened by a bot or app account, or by an account Mergepace can't tell, keep the old words. See [merge rules](../../merge-rules.md).

---
week: 2026-12-07
kind: You can now
---
- **Unblock a pull request held by an agent check that never ran.** When an agent reports a check as failed only because it couldn't run it where it works (no Docker in its session, say), press **Mark as not run here** next to that check on the Rules page, under the pull request in "What this means for your open pull requests", and say why in one line. The check then counts once CI passes on that commit, like any check an agent couldn't run; a new push needs its checks again. Only people who may change the repository's setup see the button, it can never mark a check as passed, and the pull request and `can_merge` show who marked it and why.

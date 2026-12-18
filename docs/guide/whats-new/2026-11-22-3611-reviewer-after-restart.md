---
week: 2026-11-16
kind: Mergepace now
---
- **A green pull request waiting for a review gets a reviewer even right after a restart.** Mergepace used to count nothing as waiting until it had checked each pull request again, so no reviewer started for a while. It now works out whether a review is needed straight away. If it can't tell yet, the reviewers line on the overview names the pull request instead of saying nothing waits.

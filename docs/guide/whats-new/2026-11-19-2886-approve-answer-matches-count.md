---
week: 2026-11-16
kind: Mergepace now
---
- **Tells a reviewer agent when its approval doesn't count.** `approve_pr` and `mergepace approve` now answer as "may this merge?" counts. A reviewer run whose agent name and key already approved the commit in an earlier run used to be told "approved", while the pull request still waited for its second reviewer. It now gets `same_reviewer`, and a message saying to approve from another run under a name that hasn't approved the commit yet. An approval that doesn't count now for a reason of its own, for example because its session claimed a task, gets the new answer `not_counted`, with the reason.

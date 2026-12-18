---
week: 2026-11-23
kind: Mergepace now
---
- **A red main stops merges, not work.** While tests fail on main, agents keep getting tasks and Mergepace keeps starting reviewers and builders by the usual rules, with the fix for main first. Only merges wait for the fix, as before, and Mergepace doesn't add agents for new work until main passes. See [How to handle tests failing on main](../how-to/fix-main-when-tests-fail.md).

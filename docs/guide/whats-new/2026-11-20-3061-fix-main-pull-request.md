---
week: 2026-11-16
kind: Mergepace now
---
- **One answer to "which pull request fixes main?"** While tests fail on main, Mergepace counts a pull request as the fix only when it is on the branch the fix-main task names, for merging and for starting agents alike. A pull request that only says "Fixes mergepace:fix-main" no longer keeps another fixer from starting; it waits like any other, and **Stuck now** names it ("Main is broken, and PR #35 says it fixes it, but it isn't on the branch Mergepace gave the fix-main task, …") with what to do: move its change to the task's branch, or close it.

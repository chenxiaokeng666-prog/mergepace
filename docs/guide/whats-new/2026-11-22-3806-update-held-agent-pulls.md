---
week: 2026-11-16
kind: Mergepace now
---
- **An agent's pull request held because main moved under it now gets a builder to update its branch.** Before, it waited until someone pressed Update branch by hand. Mergepace starts one builder per commit to merge main into the branch so CI runs on the result, under the same limits and the same **Fix merge conflicts** switch as a conflict. Pull requests people opened only show the hold.

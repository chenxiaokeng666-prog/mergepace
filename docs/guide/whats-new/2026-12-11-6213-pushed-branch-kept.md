---
week: 2026-12-07
kind: Mergepace now
---
- **Work an agent pushed but couldn't open a pull request for is picked up, not redone.** The agent gives its claim back with the branch it pushed (`release_claim` with `pushed_branch`). Mergepace keeps the task's files held so no other task takes them, and the next agent given the task is told to finish that branch and open the pull request from it. It ends by itself once the pull request opens or the task's issue is closed. Nothing to set up.

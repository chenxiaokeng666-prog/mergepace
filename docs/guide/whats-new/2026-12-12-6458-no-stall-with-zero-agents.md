---
week: 2026-12-07
kind: Mergepace now
---
- **A repository no longer sits with pull requests open and no agent on them.** A pull request whose tests pass and that waits only for agent checks gets a second builder if the first left without reporting, and another round once the base branch moves. A red pull request whose fixers gave up gets another fixer after the base branch moves, told to merge it first, and several red pull requests failing the same test are named as one shared cause. When builders answer a review without pushing, a reviewer looks at the same commit again. `repo_status` says when no agent works while pull requests are stuck, the pace reason names a pull request that has waited far too long, and a person's own connector session can hand a set-aside task out again with `hand_out_again`.

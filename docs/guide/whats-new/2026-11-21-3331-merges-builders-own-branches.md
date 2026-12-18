---
week: 2026-11-16
kind: Mergepace now
---
- **Approved agent pull requests on any branch name get merged.** When an agent claims its task through Mergepace and opens its pull request from the same account, Mergepace now merges it once the merge rules allow it, even when its branch isn't named like an agent's (for example `fix/…` or `builder-…`). Before, those waited under **Stuck now** for someone to merge them by hand. Pull requests from forks, and ones whose task another account claimed, still aren't merged by Mergepace.

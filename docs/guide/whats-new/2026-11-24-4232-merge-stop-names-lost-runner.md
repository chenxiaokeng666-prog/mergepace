---
week: 2026-11-23
kind: Mergepace now
---
- **The merge stop says when main's CI runner was lost.** When main goes red right after a merge only because its CI runner was lost, Today, the Rules tab and `can_merge` now say "main's CI runner was lost, not a test failure" and link the run to re-run, instead of "tests started failing". Merging stops and resumes as before.

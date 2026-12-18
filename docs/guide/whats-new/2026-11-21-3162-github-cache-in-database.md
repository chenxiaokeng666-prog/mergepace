---
week: 2026-11-16
kind: Mergepace now
---
- **A deploy or restart no longer reads everything from GitHub again.** With the database, Mergepace keeps GitHub's answers there, so new server copies start with them and GitHub's "not changed" answers, which don't count against the hourly API limit, keep coming. Frequent deploys use up much less of the limit.

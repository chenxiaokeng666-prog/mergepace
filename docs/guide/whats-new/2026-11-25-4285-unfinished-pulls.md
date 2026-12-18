---
week: 2026-11-23
kind: Mergepace now
---
- **Unfinished agent pull requests no longer hold their tasks forever.** A draft pull request an agent left, with nobody on its task and no news for as long as a claim lasts, gets a builder to continue it on the same branch (no second pull request), and Stuck now lists it as `abandoned_draft`. An approved pull request that Mergepace couldn't bring up to date with main now gets a builder to merge main, and Stuck says so.

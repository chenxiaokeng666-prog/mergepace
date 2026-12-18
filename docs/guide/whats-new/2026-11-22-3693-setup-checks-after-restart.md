---
week: 2026-11-16
kind: Mergepace now
---
- **Restarting Mergepace no longer re-reads every repository's Setup checks at once.** Checks saved less than a round (15 minutes) ago are kept and checked again in the next round, and the first round after a restart starts at a random point, so server copies that restart together don't all read the git host at the same moment. This saves calls against your git host's API limit.

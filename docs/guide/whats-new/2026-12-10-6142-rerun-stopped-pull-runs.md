---
week: 2026-12-07
kind: Mergepace now
---
- **A pull request's cancelled or never-started CI is run again once.** With `ci: {rerun_stopped_on_pulls: true}` in your repository's `.mergepace.yml`, Mergepace asks GitHub to run a stopped run of a pull request's newest commit again, the moment GitHub says it stopped. A run already on its second attempt is left alone, and so is a run of an older commit. If it stops again, or GitHub refuses, Stuck now says so and **Run again** stays a button. It's off by default.

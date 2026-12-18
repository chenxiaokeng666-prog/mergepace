---
week: 2026-12-14
kind: Mergepace now
---
- **A pull request's CI that failed before any test ran is run again once.** When a job fails while it sets up (for example a database container that won't start on the runner), and no test ran, Mergepace asks GitHub to run it again, with the same `ci: {rerun_stopped_on_pulls: true}` setting in your repository's `.mergepace.yml`. A run where a test failed is never run again, so a real failure still goes to an agent. It's off by default.

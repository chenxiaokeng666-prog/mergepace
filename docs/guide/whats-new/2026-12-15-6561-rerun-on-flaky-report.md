---
week: 2026-12-14
kind: You can now
---
- **Let Mergepace run a flaky pull request's failed jobs once, instead of starting builder after builder.** When a builder reports that the only failure on its pull request is a flaky test outside its change, Mergepace asks GitHub to run the failed jobs of that commit again, once, and starts no other builder for it until they finish. If they fail again, a builder starts as usual and is told so. Turn it on with `ci: {rerun_reported_flaky_on_pulls: true}` in your repository's `.mergepace.yml`; it's off by default.

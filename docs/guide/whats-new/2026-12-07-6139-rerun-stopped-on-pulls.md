---
week: 2026-12-07
kind: Mergepace now
---
- **A new setting for pull requests whose CI stopped on its own.** Add `ci: {rerun_stopped_on_pulls: true}` to your repository's `.mergepace.yml` and, when a pull request's newest commit has a run that was cancelled or never started, Mergepace runs it again once. It's off by default and needs the GitHub App's Actions: read and write permission.

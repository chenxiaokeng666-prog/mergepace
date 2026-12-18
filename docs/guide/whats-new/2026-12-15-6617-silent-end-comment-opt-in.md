---
week: 2026-12-14
kind: Mergepace now
---
- **Mergepace comments on a pull request about a builder that stopped silently only when you've turned on hand-offs.** Writing to your repository is opt-in, so this comment now needs `handoff.open_pull_request: true` (the same setting that lets Mergepace open pull requests and ask questions for your agents). Without it the stop is still counted: the next builder is on the strong tier, and Stuck names what the builders said.

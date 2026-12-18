---
week: 2026-11-23
kind: Mergepace now
---
- **Mergepace now merges and reviews pull requests covered by "Needs no tests".** A pull request no check ran on, whose changed files are all in **Needs no tests**, used to be allowed by the rules but still waited for a person. Mergepace now merges it when the rules allow (if it merges your agents' pull requests), starts a reviewer agent when the rules ask for one, and counts it as ready. A file outside the list, or a check that fails or is still running, still waits for tests.

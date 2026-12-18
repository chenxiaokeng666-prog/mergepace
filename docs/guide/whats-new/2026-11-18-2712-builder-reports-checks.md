---
week: 2026-11-16
kind: Mergepace now
---
- **Builders started by Mergepace now report their checks.** After each push (a new pull request, a fix or a conflict fix), the builder text tells the agent to report the checks it ran on that commit with `report_checks`. Before, a repository that turned on **Agent checks must pass** with Mergepace's own builder text got no merges, because nothing was ever reported.

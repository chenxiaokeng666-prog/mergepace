---
week: 2026-12-14
kind: Mergepace now
---
- **A cancelled duplicate CI run no longer reads as "CI stopped".** When two runs of the same check ran on a commit and one was cancelled (by a concurrency group, say) while the other passed, Mergepace now counts the check as passed instead of asking for a re-run. A check whose only runs were cancelled still reads as stopped.

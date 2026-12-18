---
week: 2026-11-16
kind: Mergepace now
---
- **`mergepace approve` no longer says "Approved" when it wasn't recorded.** A reviewer past its most reviews per run now gets the reason and a non-zero exit, so it knows its review doesn't count. The connector's `approve_pr` tool and docs also describe the `not_counted` answer. See [the command line](../reference/command-line.md).

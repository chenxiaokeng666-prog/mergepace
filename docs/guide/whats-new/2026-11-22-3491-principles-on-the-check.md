---
week: 2026-11-16
kind: Mergepace now
---
- **Your principles show on the merge rules check.** Each principle a rule checks gets a line on the pull request: ✓ when it passes, ⚠ when a Warn one fails, ✗ when a Block-merge or Send-back one fails. A ✗ turns the check red and Mergepace doesn't merge that commit until a newer one passes. Only the result, the file and the line are kept, never the changed text itself.

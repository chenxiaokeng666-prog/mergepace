---
week: 2026-11-16
kind: Mergepace now
---
- **Reads a second reviewer's request for changes.** A comment such as `Second review on <commit>: Request changes` (one word before "review") from someone with write access now holds the pull request and starts a builder to fix it at once, as `Review on <commit>: Request changes` does. Before, it was missed and another reviewer was started on the same commit. Approvals are unchanged: only the exact `Review on <commit>: Approve` line counts.

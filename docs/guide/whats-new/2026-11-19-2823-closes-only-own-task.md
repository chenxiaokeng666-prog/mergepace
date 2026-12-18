---
week: 2026-11-16
kind: Mergepace now
---
- **Tells builders to close only their own task.** A pull request's description or commit message names any other issue as a plain "#N", never after Closes, Fixes or Resolves, not even in a quote. Before, quoting another pull request's "Closes #N" closed that issue on merge, and its task dropped out of the queue with its work unmerged.

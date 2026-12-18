---
week: 2026-11-23
kind: Mergepace now
---
- **Mergepace now remembers which pull requests it added to the merge queue, across restarts.** A restart or another Mergepace server no longer adds them again (which showed on Stuck as a refused merge), and a merge the queue makes counts as Mergepace's in the merge's audit entry, however long it waited.

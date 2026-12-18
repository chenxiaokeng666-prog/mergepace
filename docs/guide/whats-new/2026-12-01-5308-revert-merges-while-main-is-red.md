---
week: 2026-11-30
kind: Mergepace now
---
- **The revert Mergepace opens by itself when a merge breaks main can merge while main is red.** With **Undo the merge by itself** on, that revert no longer waits behind the failing tests or the stop after a bad merge; it still needs what your merge rules ask. A revert opened by a person waits as before. The task to fix main is now called "Fix #N: it broke main", links the revert, and goes first to the agent that made #N.

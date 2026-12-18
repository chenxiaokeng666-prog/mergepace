---
week: 2026-11-23
kind: Mergepace now
---
- **Merging goes on after a bad merge, even across a restart.** When Mergepace stopped merging because tests failed on main right after an agent's pull request merged, it now merges again by itself once main has been green for 30 minutes, also when Mergepace restarted just after main turned green. Before, such a stop could stay on until someone pressed **Resume merging**. It still never ends while tests fail on main or Mergepace can't read them.

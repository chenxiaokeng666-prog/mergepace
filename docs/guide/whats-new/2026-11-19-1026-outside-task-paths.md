---
week: 2026-11-16
kind: Mergepace now
---
- **Changes outside a task's Paths wait for a reviewer agent.** When an agent's pull request changes files its task's `Paths:` line doesn't cover, the ready-made rules that let agents merge (`only_docs`, the default, `small_changes` and `tests_pass`) no longer let the agent merge it: a reviewer agent approves first (or whatever "Anything else" asks, if that's stricter). The merge rules check lists those files. If Mergepace can't read the task's Paths just then, it waits for a reviewer too. Your own rules can use the new condition `outside_paths: true` ("Changes files outside its task's Paths"). Rules you saved as lines keep exactly what you saved until you save them again.

---
week: 2026-12-07
kind: Mergepace now
---
- **Merge trains form when several pull requests are ready.** Mergepace now saves which approved pull requests are ready for a merge train, so two that became ready on different copies of the server, or before a restart, still go into one train. While two or more are ready, none is brought up to date on its own: they are tested together. `repo_status` has a `train` line that says which train runs, or why none does.

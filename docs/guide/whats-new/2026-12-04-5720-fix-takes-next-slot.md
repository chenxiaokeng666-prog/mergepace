---
week: 2026-11-30
kind: Mergepace now
---
- **A fix for an open pull request goes before new work**: when the pace target has room for one more agent and a pull request needs a fix (requested changes, failing tests or a conflict), that fix takes the place first and new tasks wait for the next one. Fixes never add agents beyond the target or "Most agents at once", and a fix is no longer held behind new work by "pace reached".

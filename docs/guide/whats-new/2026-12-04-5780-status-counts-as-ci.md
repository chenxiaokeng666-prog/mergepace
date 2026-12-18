---
week: 2026-11-30
kind: Mergepace now
---
- **A commit status counts like a check run of the same name.** If your CI posts a status (for example `ci`) after a check of that name was cancelled, a newer green status now counts: Mergepace no longer says "CI was stopped", and main no longer reads as broken when a newer green status follows a failed check of that name.

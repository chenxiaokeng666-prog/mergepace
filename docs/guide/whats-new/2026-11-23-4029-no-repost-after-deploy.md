---
week: 2026-11-23
kind: Mergepace now
---
- **Makes fewer GitHub calls after a deploy.** After a restart, Mergepace no longer posts the merge rules check again on pull requests whose result hasn't changed, however long ago it was posted. Only checks whose result changed are posted.

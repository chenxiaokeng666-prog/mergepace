---
week: 2026-11-09
kind: Mergepace now
---
- **Running the Cloud Run setup script again is safer.** When nothing changed, a re-run makes no new revision. If it can't read the service it would deploy over, it stops instead of overwriting it. It also tells you when visitors aren't on the latest revision. On a project where Cloud Run is off, the first run now works.

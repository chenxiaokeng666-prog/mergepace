---
week: 2026-11-30
kind: Mergepace now
---
- **Several server copies hear about changes instead of asking.** When you run more than one copy of Mergepace, a settings change or a dropped repository on one copy now reaches the others at once, through the database connection they already keep open. Each copy asks the database only once a minute as a safety net, so extra copies add far fewer database queries. If that connection is lost, copies go back to asking every few seconds until it returns.

---
week: 2026-11-16
kind: Mergepace now
---
- **The Report loses fewer events, and tells you when one is lost.** Events are now written to the database first in every save, also when the server stops, so a slow database no longer uses up the time they need. One event the database refuses no longer holds up all the others. If any are dropped, the Report says how many since the server started (it says nothing when none were).

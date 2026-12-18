---
week: 2026-12-07
kind: Mergepace now
---
- **The Report opens at once.** Waits behind another task and merge limits, which Mergepace used to read from your git host while the Report loaded, are now kept per repository. The Report shows the last saved ones with how old they are ("from 15 minutes ago · updating") and reads them again behind the page, so a slow git host never holds the Report up. Undo and the other buttons still decide from fresh data.

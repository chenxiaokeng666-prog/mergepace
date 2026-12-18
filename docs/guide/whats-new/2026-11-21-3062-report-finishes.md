---
week: 2026-11-16
kind: Mergepace now
---
- **The 14- and 30-day Report finishes on a hosted server.** Every copy of the server shares one read, so the Report shows the numbers when they're in, whichever copy answers. **Download the data (JSON)** stays off with "Not ready yet" until the file has the numbers and the changed files, so it never saves a status line instead; `report.json` answers `202` with `Retry-After` until then, and starts the read if none runs.

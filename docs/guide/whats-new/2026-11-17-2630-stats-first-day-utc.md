---
week: 2026-11-16
kind: Mergepace now
---
- **Keeps agents' daily numbers whatever time zone the server is in.** On a server behind UTC, an agent whose only activity fell early on the first kept day could lose its saved row. The first kept day is now always a full UTC day. The "budget held starts" hint also says "tasks and reviews" when both were waiting.

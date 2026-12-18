---
week: 2026-11-09
kind: Mergepace now
---
- **Tests a stopped launcher on its own.** A launcher marked "Stopped starting" gets a test run 30 minutes after its last start, then less and less often (up to every 6 hours, at most 4 a day). When the cause went away, it starts agents again with no one acting.

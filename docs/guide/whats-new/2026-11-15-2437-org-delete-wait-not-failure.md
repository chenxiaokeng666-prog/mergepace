---
week: 2026-11-09
kind: Mergepace now
---
- **Says when a batch didn't go through while an organization's data waits for its GitHub server.** On the **Stop using Mergepace** page, a deletion that started without knowing the organization's GitHub server now also says "The last batch didn't go through" after a real failure. Waiting for the server no longer counts as a failure, so that line is never shown for the wait alone.

---
week: 2026-11-23
kind: Mergepace now
---
- **Setup's merge queue row catches up once Mergepace's app gets the queue's events.** After you turn on the merge queue's event for Mergepace's app, the first one GitHub sends makes Mergepace ask again, so the row is done instead of still asking for a step you already took. And when Mergepace can't ask GitHub in time, the row says it couldn't check rather than showing an old answer.

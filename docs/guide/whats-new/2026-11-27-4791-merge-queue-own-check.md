---
week: 2026-11-23
kind: Mergepace now
---
- **Setup now tells whether Mergepace's own check gets your merge queue's events.** With `merge.queue` on, the merge queue row is done once both your CI and Mergepace's check run on the queue, and says what to turn on when Mergepace's app doesn't get the queue's events, with a link to the app's settings for whoever runs your Mergepace server. Mergepace asks GitHub once for the whole server, saves the answer, and asks again only when an install accepts new permissions.

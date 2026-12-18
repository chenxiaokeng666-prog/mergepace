---
week: 2026-11-23
kind: You can now
---
- **Give Mergepace a tick, for hosts that bill per request (first part).** Set `MERGEPACE_BACKGROUND=requests` and `MERGEPACE_TICK_SECRET`, and call `POST /internal/tick` with that secret every minute: Mergepace then does its due background work on each tick and a little at the end of each request. Only a small part of the background work runs this way so far, so keep CPU always on until the rest follows. Most people keep the default and change nothing; see [Pay-per-request hosting](../../hosting.md#pay-per-request-hosting).

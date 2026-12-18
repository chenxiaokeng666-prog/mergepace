---
week: 2026-11-16
kind: Mergepace now
---
- **Setup tells you when Mergepace can't tell callers apart behind a proxy.** If you run Mergepace behind your own proxy and haven't set `MERGEPACE_CLIENT_IP_HEADER`, every caller looks like the proxy, so one sender's bad tries could hold the code host's webhooks too. The server admin's Setup page now names the header to set. Nothing changes if you have no proxy.

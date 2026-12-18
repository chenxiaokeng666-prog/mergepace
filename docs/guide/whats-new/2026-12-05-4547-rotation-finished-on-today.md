---
week: 2026-11-30
kind: Mergepace now
---
- **Mergepace tells whoever runs the server when a token key change is done.** After you change `MERGEPACE_TOKEN_KEY`, Today › Needs you shows server admins "Rotation finished: remove the old value" once every saved secret is on the new key, so you no longer have to watch the logs. It stays after a restart, and goes once the server starts without `MERGEPACE_TOKEN_KEY_OLD`.

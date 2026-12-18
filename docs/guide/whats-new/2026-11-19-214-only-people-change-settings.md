---
week: 2026-11-16
kind: Mergepace now
---
- **Only people change settings.** A settings change sent with an agent access key, the server-wide key or the connector's sign-in is refused: "Agents can't change settings. Ask an admin to change them on the Settings page." That includes `POST /api/v1/launchers/settings`: change the start budget as "Agent starts a day" on the repository's Rules page instead. Agents can still read settings, and pausing works as before.

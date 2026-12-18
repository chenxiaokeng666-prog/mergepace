---
week: 2026-11-16
kind: You can now
---
- **Run Mergepace on a private network.** If your launchers, trackers or notifiers are on your own network, list their addresses under `outbound.allow` in the server's settings file (and a proxy under `outbound.proxy` if your calls must go through one), then restart. A launcher on an allowed address can now be saved, and Setup shows whoever runs the server what was allowed. Leave it out and nothing changes: Mergepace still calls only public addresses.

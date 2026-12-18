---
week: 2026-11-30
kind: Mergepace now
---
- **No agent is started for a pull request that only fails main's tests, even when your CI names its jobs differently.** While main is broken, a pull request whose failing tests all fail on main shows "Waits for main to be fixed". This now works when pull requests and main run their tests in different jobs (for example one job on pull requests, several parts on main), so agents no longer start for it and stop with nothing to do.

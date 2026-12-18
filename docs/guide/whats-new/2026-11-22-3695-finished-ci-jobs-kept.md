---
week: 2026-11-16
kind: Mergepace now
---
- **A restart asks GitHub for less.** Once a CI run's attempt has finished, Mergepace reads its jobs from GitHub one time and keeps them in its database. A restarted or newly started copy uses what is kept instead of asking GitHub again, so fewer of your GitHub calls are used. A re-run is read fresh.

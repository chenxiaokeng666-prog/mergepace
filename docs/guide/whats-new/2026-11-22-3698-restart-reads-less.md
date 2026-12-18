---
week: 2026-11-16
kind: Mergepace now
---
- **A restart reads each repository from GitHub less.** Mergepace keeps what it last read of each repository (open pull requests and their files, recent merges, the CI queue and main's runs) in its database. A restarted or newly started copy uses what was read less than a minute ago instead of asking GitHub again. A change GitHub tells Mergepace about is still read fresh.

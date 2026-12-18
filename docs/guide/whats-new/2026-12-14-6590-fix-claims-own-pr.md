---
week: 2026-12-14
kind: Mergepace now
---
- **A worker can fix the pull request its own account opened.** A worker key's agent names carry no GitHub login, so a pull request opened by the account that made the key wasn't seen as the worker's own: the fixer was refused with "too many pull requests open" or "files already in progress", and the pull request sat. Mergepace now treats a pull request by the key's maker as its own, and a fix for an open pull request never counts against the open pull request limit.

---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace now asks GitHub for repository IDs less often.** It keeps each repository's ID for up to an hour instead of 5 minutes, so settings, launchers and merges keep working when GitHub's API limit runs low. When a repository is deleted, renamed or transferred, or the app is removed from it, GitHub's webhook drops the kept ID at once, so a new repository under the same name never gets the old one's settings.

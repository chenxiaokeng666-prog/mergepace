---
week: 2026-11-16
kind: Mergepace now
---
- **Renames, transfers and uninstalls on GitHub now carry over to settings.** A repository renamed on GitHub keeps its settings and its project under the new name, and so does every repository of an organization that is renamed. A repository moved to another owner leaves its project and its old organization's settings and locks, and follows the new organization's; its own settings stay, its own launchers are paused until someone with write access resumes them, and its open pull requests are checked again under the new rules. Each change has an entry in the history, and a transfer's lists everything that got looser. When Mergepace is uninstalled from an organization, its settings are kept 30 days: install it again within that time and they are back; after that, they are deleted, with a history entry.

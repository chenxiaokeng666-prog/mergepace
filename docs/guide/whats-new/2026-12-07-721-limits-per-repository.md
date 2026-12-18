---
week: 2026-12-07
kind: You can now
---
- **Set the most open tasks and the most waiting workers for one repository.** "Most open tasks" (default 1,000) caps Mergepace's own task list for the repository; "Most waiting workers" (default 100) caps how many worker slots may wait for its work at once. Both are inherited from the server, organization and project, and a repository can only lower them, never raise them above the level above. Nothing changes until you set a lower number. See [Limits per repository](../reference/settings-file.md#limits-per-repository).

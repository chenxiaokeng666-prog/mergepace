---
week: 2026-11-16
kind: You can now
---
- **Add tasks to Mergepace's own list from the command line or the API.** `mergepace task add --title "Fix the login page"` adds a task, `mergepace task edit` changes it and `mergepace task remove` removes it; the API does the same with `POST`, `PATCH` and `DELETE /api/v1/tasks`. Use an access key made for the repository: the server-wide key can't change tasks. Turn the list on in Rules, under Where tasks come from, so agents get its tasks. See [Mergepace's list](../../tasks.md#mergepaces-list).

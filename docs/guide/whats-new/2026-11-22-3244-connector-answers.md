---
week: 2026-11-16
kind: Mergepace now
---
- **Clearer answers when a call is wrong.** If an agent sends the wrong kind of value (for example `"checks": "bad"` to `report_checks`), the answer now names the field and the shape it needs. A usage report with a start or end time in the future is refused and says what to send instead. Asking about a repository you can't see now points to `my_repos` and the install link. The API reference also lists the launcher, integration and CI sign-in routes, and the hosting guide lists `GITHUB_API_URL`, `MERGEPACE_GITHUB_URL` and `MERGEPACE_STATE`.

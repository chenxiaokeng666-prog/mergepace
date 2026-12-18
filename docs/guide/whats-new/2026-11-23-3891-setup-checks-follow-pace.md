---
week: 2026-11-23
kind: Mergepace now
---
- **Setup checks read quiet repositories less often.** Mergepace now checks each repository's Setup on that repository's own pace: every 15 minutes while agents or pull requests are active, then every 30 minutes, hourly and every 3 hours as it goes quiet, and not at all after a week with nothing happening. An event, an agent call or a visit to the repository's page starts it again, and **Check again** always reads now. This uses far fewer of your GitHub API calls, and its calls show as "setup checks" on Report › GitHub calls.

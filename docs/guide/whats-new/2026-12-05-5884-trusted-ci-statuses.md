---
week: 2026-11-30
kind: You can now
---
- **Count a CI status posted by the agents' own account.** If your CI posts its commit status with the same account your agents use (for example a self-hosted CI posting with your token), Mergepace ignored that green status and pull requests waited for tests forever. List the status name and account under `ci.trusted_statuses` and that one status counts; every other status from a commit author is still ignored. It's off unless you set it. See [the settings file](../reference/settings-file.md#ci).

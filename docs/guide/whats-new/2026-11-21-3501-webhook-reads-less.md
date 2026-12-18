---
week: 2026-11-16
kind: Mergepace now
---
- **Fewer reads of GitHub after each webhook.** A webhook now makes Mergepace read again only what it changed: an issue the task list, a pull request just that pull request (taken from the webhook itself, its files only when new commits came), and a CI run or a push to the default branch that branch's runs and the CI queue. Events that come in a burst, like a CI run's jobs finishing, make one read about 10 seconds after the first, and agents are started then. Handing out a task still reads what changed at once.

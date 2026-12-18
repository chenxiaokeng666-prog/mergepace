---
week: 2026-12-07
kind: You can now
---
- **Let Mergepace open the pull request a builder couldn't.** Turn on `handoff.open_pull_request` in the settings file, and when a builder pushes its work but can't open the pull request, Mergepace opens it from that branch itself, closing the task. It's off by default, because it writes to your repository; when off, the next builder opens it as before.

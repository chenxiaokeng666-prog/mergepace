---
week: 2026-11-23
kind: Mergepace now
---
- **Waits instead of starting builder after builder when a fix can't take its files.** When a builder started to fix a pull request is turned away because another agent is working on a file the fix needs, or because the pull request's task needs a person to allow it on Today, Mergepace now starts no other builder for it until that agent is done or the task is allowed. The repository page says what it waits for.

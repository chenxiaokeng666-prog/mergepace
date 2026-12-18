---
week: 2026-11-23
kind: Mergepace now
---
- **Pull requests waiting because main moved keep moving after Mergepace restarts.** Mergepace works the wait out again after a restart or a deploy, with one read per pull request, then updates the branch or starts a builder as before. They no longer sit on "Waiting: main moved under this pull request" until something else changes.

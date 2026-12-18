---
week: 2026-12-14
kind: Mergepace now
---
- **A run that is told to wait for its pace no longer comments on the pull request.** When a builder asks to fix a pull request and Mergepace answers "claim again in about a minute" (`pace_reached`), the run stops quietly instead of posting "Can't claim this task yet" again. For other refusals it comments once, and only with something new.

---
week: 2026-11-09
kind: Mergepace now
---
- **Counts a run's calls under any account it took its start with.** A run that signs in as its own account (for example a reviewer that isn't the account its launcher runs as) now counts as calling Mergepace once `start_info` has given it its start, so its launcher is no longer marked "Stopped starting" while its runs work. Another account naming the start still counts for nothing.

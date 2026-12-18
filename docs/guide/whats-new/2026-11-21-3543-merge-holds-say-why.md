---
week: 2026-11-16
kind: Mergepace now
---
- **When Mergepace waits to merge a pull request, it says why and until when.** If the merge rules allow a pull request but Mergepace doesn't merge it yet (the merges-per-hour limit, the hour after it missed an update from GitHub, a pause, settings still loading after a restart, a merge GitHub refused), `repo_status`'s `held` now has a line for it: "#N can be merged, but Mergepace doesn't merge it yet: …", with the time it tries again where that's known. And when nothing from GitHub would wake it, for example right after a restart, Mergepace checks the pull request again by itself and merges it, instead of waiting up to a few hours.

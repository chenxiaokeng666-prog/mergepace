---
week: 2026-12-14
kind: Mergepace now
---
- **A branch a builder hands back is no longer dropped when Mergepace can't read your settings.** Before, a failed read of `.mergepace.yml` was treated as "`handoff.open_pull_request` is off": the builder was told so and its pull request was never opened. Now the builder is told Mergepace couldn't read the setting just now, the hand-off stays saved, and the pull request is opened once the setting can be read. With the setting really off, nothing changes.

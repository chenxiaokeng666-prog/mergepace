---
week: 2026-11-30
kind: Mergepace now
---
- **Reads the merge train settings.** `merge.train` (`auto` or `off`) and `merge.train_size` (2 to 20, 6 by default) in `.mergepace.yml` set Mergepace's own merge train, for repositories whose code host has no merge queue: ready pull requests will be tested together on one branch instead of one CI run per merge. Trains don't merge anything yet; a size outside 2 to 20 is now refused with what to write instead. See [Merge queue](../../merge-queue.md#when-your-code-host-has-no-queue-mergepaces-merge-train).

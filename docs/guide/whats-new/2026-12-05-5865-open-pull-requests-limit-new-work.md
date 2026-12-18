---
week: 2026-11-30
kind: Mergepace now
---
- **New work waits while too many pull requests are open.** Mergepace now hands out no new task once the agents' open pull requests (reviewed or not) are at or over what can land in 2 hours, however low "Fewest agents at once" is. Today and `repo_status` say, for example, "Landing is the limit: 30 pull requests open, about 4 can merge in 2 hours. New work waits until fewer are open." Fixes, reviews and merges go on, and new work starts again as pull requests merge or close. There is nothing to set.

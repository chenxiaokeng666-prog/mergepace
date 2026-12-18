---
week: 2026-11-23
kind: You can now
---
- **Set a merge queue in `.mergepace.yml`.** `merge.queue: github_merge_queue` tells Mergepace to use GitHub's merge queue for the pull requests your rules allow, instead of merging them one by one. It's off by default and never changes what may merge. Mergepace starts adding pull requests to the queue in a coming update; until then it merges as before. See [merge queue](../../merge-queue.md) for what your CI needs first.

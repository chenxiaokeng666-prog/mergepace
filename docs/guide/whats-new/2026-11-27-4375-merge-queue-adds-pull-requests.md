---
week: 2026-11-23
kind: Mergepace now
---
- **Adds allowed pull requests to your merge queue.** With `merge.queue: github_merge_queue` in `.mergepace.yml`, the agents' pull requests your rules allow go to GitHub's merge queue at exactly the commit the rules checked, instead of Mergepace merging them one by one. A pull request the queue takes out shows on Stuck now with the reason, like a refused merge, and is added again after 10 minutes. Mergepace's check also runs on the queue's own commits, and turning merging off on the Settings page stops the agents' pull requests in the queue too. Make your CI run on `merge_group` first: see [merge queue](../../merge-queue.md).

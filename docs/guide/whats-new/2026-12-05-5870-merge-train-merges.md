---
week: 2026-11-30
kind: Mergepace now
---
- **Tests waiting pull requests together, then merges them.** Where your code host has no merge queue and trains are on (`merge.train`, on by default once [Setup's train row](../../merge-queue.md#what-a-train-needs) is done), an approved pull request whose branch would need bringing up to date goes into a merge train instead. Once the train's CI passes, Mergepace merges its pull requests one by one, each on the exact commit that was tested, and stops if anything else merged meanwhile. A failed train merges nothing, and a new push or a changes request takes a pull request out. See [Merge queue](../../merge-queue.md#when-your-code-host-has-no-queue-mergepaces-merge-train).

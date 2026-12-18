---
week: 2026-11-30
kind: Mergepace now
---
- **Setup checks what the merge train needs.** Where your code host has no merge queue, Setup now shows a row for Mergepace's merge train. It stays off, and says why, until your CI runs on pushes to `mergepace/train/**` (the row gives the line to add) and your code host no longer asks for branches to be up to date before merging. Trains don't merge anything yet. See [Merge queue](../../merge-queue.md#what-a-train-needs).

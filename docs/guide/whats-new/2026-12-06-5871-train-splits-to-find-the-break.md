---
week: 2026-11-30
kind: Mergepace now
---
- **A merge train whose tests fail finds the pull request that breaks it.** Mergepace splits the train in halves and tests each half as its own train, down to single pull requests. The halves that pass merge; a pull request that fails alone, twice, leaves the train with "failed in train: <check>" and merges on its own once fixed; one that passes on its second try counts as flaky and merges. Nothing merges from a train or half whose tests fail. See [Merge queue](../../merge-queue.md#when-the-trains-ci-finishes).

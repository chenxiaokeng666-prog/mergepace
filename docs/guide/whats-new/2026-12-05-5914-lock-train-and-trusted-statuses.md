---
week: 2026-11-30
kind: You can now
---
- **Hold the merge train and trusted CI statuses from above.** The server's `lock:` now takes `merge.train` (locked, or only stricter so repositories can only turn it off) and `merge.train_size`. Organizations and projects can set `ci.trusted_statuses` for their repositories; with only stricter, a level below can keep fewer of the statuses, never add one, and adding one shows a "Looser:" line first. See [Organization rules in detail](../reference/organization-rules-in-detail.md#trusted-ci-statuses).

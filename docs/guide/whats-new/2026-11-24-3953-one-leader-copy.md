---
week: 2026-11-23
kind: Mergepace now
---
- **Several server copies decide as one.** When you run more than one copy of Mergepace on one database, each repository's decisions (merge checks, merges, the merge stop and starting agents) are made by one copy, its leader. A webhook or a check that reaches another copy is passed to the leader and acted on there, once. If the leader stops, another copy takes over within a minute. See [Several copies](../../hosting.md#several-copies).

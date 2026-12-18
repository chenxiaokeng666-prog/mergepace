---
week: 2026-11-23
kind: You can now
---
- **Turn off waiting for a fresh base.** On the Rules tab, under **Merge safety › Slow merging down**, untick **Wait for a fresh base before merging** and Mergepace merges a pull request the rules allow without first waiting for tests on the updated branch when main changed the same folders. It stays on unless you turn it off; turning it off lists the "Looser:" line first, and Recent changes shows who changed it. For every repository at once, set `merge.fresh_base: false` in the server's `.mergepace.yml`.

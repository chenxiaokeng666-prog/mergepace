---
week: 2026-11-23
kind: You can now
---
- **Keep an approval when only main is merged in.** On the Rules tab, under **Merge safety**, tick **An approval counts after main is merged in**: when the only new commit on an approved pull request merges main in and its own changes are the same, the reviewer's approval through Mergepace still counts, so no reviewer is started again for the catch-up. Tests still have to pass on the new commit, and the merge check says "Approved on 1a2b3c4; since then only `main` was merged in." It's off unless you turn it on; turning it on lists the "Looser:" line first. For every repository at once, set `merge.approval_carries_over: true` in the server's `.mergepace.yml`.

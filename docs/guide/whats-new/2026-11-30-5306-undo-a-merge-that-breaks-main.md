---
week: 2026-11-30
kind: You can now
---
- **Choose to have Mergepace undo a merge that breaks main.** On the Rules tab, under **Merge safety**, open **Change** on "Slow merging down" and tick **Undo the merge by itself** under "When a merge breaks main" (or set `merge.auto_revert: true` in `.mergepace.yml`). It's off unless you turn it on, because it writes to your repository; turning it on lists the "Looser:" line first. For now the choice is only saved: opening the revert pull request comes in a later release.

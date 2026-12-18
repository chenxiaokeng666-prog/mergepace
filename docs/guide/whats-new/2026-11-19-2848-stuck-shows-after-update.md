---
week: 2026-11-16
kind: Mergepace now
---
- **Stuck pull requests show on time, even right after an update.** A merge conflict, stopped tests, or a pull request the rules allow but nobody merged now counts from when Mergepace first saw it on that commit, and that start is saved. Before, every update or restart began the 30 minutes again, so on a busy day these could stay hidden for hours. A new commit still starts over.

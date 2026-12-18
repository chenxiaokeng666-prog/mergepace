---
week: 2026-11-23
kind: Mergepace now
---
- **A pull request is brought up to date with main only after its review, not before.** Before, main kept being merged into a pull request while it waited for a reviewer, so its tests started over and the review never began. Now the reviewer starts once tests pass on the pull request's own changes, and the catch-up with main happens once, right before it merges. A real merge conflict is still fixed right away.

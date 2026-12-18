---
week: 2026-11-16
kind: Mergepace now
---
- **Never merges with failing tests, whatever a repository's own rules say.** Every server now has a minimum that each repository's merge rules are decided with: a pull request merges only when both allow it, so rules that put "Risky files" before "Tests not passing", or leave the tests line out, can't let an agent merge while tests fail. When the minimum is what holds a pull request, its answer says "From this server's minimum". Whoever runs the server can change it or turn it off under `lock:` in the server's `.mergepace.yml` (see the merge rules docs).

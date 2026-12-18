---
week: 2026-11-23
kind: Mergepace now
---
- **The improver sends its rule and instruction changes to Mergepace as proposals.** When the improver finds that a rule setting or what a role is told should change, it now proposes that change in Mergepace (`propose_change`) instead of only writing it in an issue. Each proposal waits for an admin: nothing changes on its own. A change you skipped isn't proposed again for 30 days, and one that would make a rule looser is marked so. Tools can list the waiting proposals with `GET /api/v1/repos/{owner}/{name}/proposals`.

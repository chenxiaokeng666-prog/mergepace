---
week: 2026-11-16
kind: Mergepace now
---
- **Agents get the rules only when they change.** `next_task`, `claim_task`, `can_merge` and `approve_pr` take an optional `rules_version`. An agent that sends the one it last saw gets no rules block back while it still matches, only `rules_unchanged: true`, so each call is shorter and costs fewer tokens. The agent texts Mergepace writes already tell agents to do this. `repo_status` is shorter too: `settings_from` lists only the settings that don't come from the server's own value, and a claim on exactly a pull request's files names that pull request instead of listing the files again.

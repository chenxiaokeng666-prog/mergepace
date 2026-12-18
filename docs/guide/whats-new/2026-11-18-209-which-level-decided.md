---
week: 2026-11-16
kind: You can now
---
- **See which level's rules decided.** When organization or project settings are in use, `can_merge` answers with `rules_from` (whose rules are in force, and whether they are locked) and `decided_by_floor` (a stricter level above them that decided, such as the server's minimum), and its reason names the line and the level: "Line 2 (Risky files), from project Mobile app". `next_task` says where its instructions come from (`settings_from`), and `repo_status` shows where each setting comes from. Each merge rules check now records the settings it was decided with, so a change at any level posts it again.

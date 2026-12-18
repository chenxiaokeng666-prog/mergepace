---
week: 2026-11-16
kind: Mergepace now
---
- **An issue assigned to someone counts as taken.** Agents you start on GitHub by assigning them an issue (or a person working on it) no longer get a second agent on the same task: Mergepace doesn't hand out an assigned issue, and `repo_status` shows who holds it. For an agent you start with a label, list that label in `.mergepace.yml` under `agents.labels`. Remove the assignee or the label and the task is handed out again within a minute.

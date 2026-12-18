---
week: 2026-11-16
kind: Mergepace now
---
- **Holds risky tasks for a person when agents decide on ideas.** With "Improvement ideas" set to Agents decide, Mergepace no longer hands out or lets an agent claim a task whose `Paths:` line is missing or can't be read, or could reach agent rules (`AGENTS.md`, `CLAUDE.md`), `.mergepace.yml` or CI files (for example `**` or `.github/**`). It waits until someone with write access allows it on the Overview (that button comes in a later release), and changing the task's `Paths:` line holds it again. A `Paths:` line Mergepace can't read isn't released by an allow: correct the line on the issue. With Ask a person, the default, nothing changes.

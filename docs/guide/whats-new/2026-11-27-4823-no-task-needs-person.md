---
week: 2026-11-23
kind: Mergepace now
---
- **An agent's pull request that names no task can't skip a person.** With Agents decide, an agent's pull request that changes agent rules, `.mergepace.yml` or CI and names no task Mergepace can find (no "Fixes #N", or only "Part of #N") now needs a person's approval, like one from a task nobody allowed. It shows under Needs you on Today with no Allow button, since there's no task to allow: approve it on GitHub, or close it.

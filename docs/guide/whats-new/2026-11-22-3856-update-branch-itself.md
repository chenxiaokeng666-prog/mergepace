---
week: 2026-11-16
kind: You can now
---
- **You can now let Mergepace merge main into an agent's green pull request itself when only main moved.** Turn on **Merge main into an agent's pull request when only main moved** under Fix merge conflicts on the Settings page (or set `branch_updates: on` in `.mergepace.yml`). Mergepace then pushes the merge commit to the pull request's branch at once, once per commit, instead of waiting for a builder to start and claim the files, which could take hours. The pull request's tests run on the result as usual. If GitHub refuses (a conflict, or a new push), a builder is started as before. It is off by default because it writes to your repository.

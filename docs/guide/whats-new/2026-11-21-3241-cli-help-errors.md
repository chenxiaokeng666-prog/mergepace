---
week: 2026-11-16
kind: Mergepace now
---
- **Clearer command line help and errors.** `mergepace logout --help` prints its help and exits normally, `mergepace approve` without `--pr` or `--head` says what each is for with an example, the help lists the planner role for `login`, `logout` and `setup --agent-user`, and `serve --addr` shows one default. When `mergepace replay` hits GitHub's rate limit without a token, it tells you to set `GITHUB_TOKEN`.

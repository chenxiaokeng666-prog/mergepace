---
week: 2026-11-16
kind: You can now
---
- **Leave out `--repo` on the command line with a repository's access key.** `mergepace next`, `claim`, `can-merge`, `approve`, `status`, `leases` and `usage` now read the repository from the access key in `MERGEPACE_TOKEN` when it's made for one repository. If `--repo` or `MERGEPACE_REPO` names another repository, the command stops at once and says which repository the key works on.

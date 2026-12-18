---
week: 2026-11-23
kind: Mergepace now
---
- **The server's repository documents reach their own organization.** A reference in the server's `.mergepace.yml` to a repository file (`git`) is now sent to the private repositories of that file's organization, and to no others. `approve_pr` answers list the references too, like `can_merge`. Agents' reads of references are counted in the numbers instead of filling a repository's recent events, and whether a repository is public is read by its ID, so a renamed or replaced repository never gets another one's references.

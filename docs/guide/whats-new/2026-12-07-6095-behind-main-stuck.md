---
week: 2026-12-07
kind: Mergepace now
---
- **Approved pull requests that only wait for a branch update now show as stuck.** When an approved agent pull request is held only because its base branch moved, and nothing will update it (no merge train, branch updates off, no builder coming), Stuck and Today list it after 30 minutes with the fix: turn on branch updates, make CI run on merge train branches, or press Update branch. See [Troubleshooting](../troubleshooting.md).

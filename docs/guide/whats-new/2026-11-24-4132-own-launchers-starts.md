---
week: 2026-11-23
kind: Mergepace now
---
- **Runs from all your launchers count again.** If one account runs a launcher with several roles and also launchers with one role (a reviewer-only one, or builders by tier), runs from those one-role launchers can take tasks and approve pull requests again. Before, `next_task` and `approve_pr` refused them with "wasn't made by launcher …". A start from a launcher another account runs is still refused.

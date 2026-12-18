---
week: 2026-11-23
kind: Mergepace now
---
- **One answer for a run's start, and a clear next step when it's refused.** `next_task`, `claim_task`, `add_files`, `renew_claim` and `approve_pr` all check a run's start ID against your launchers the same way, including after you add a launcher with several roles while runs are working. When a start is refused because the launcher that made it doesn't run as your account now (it was removed or changed on Team › How agents start), the answer says so and tells the run to give back its claim and stop, so an admin can check that launcher.

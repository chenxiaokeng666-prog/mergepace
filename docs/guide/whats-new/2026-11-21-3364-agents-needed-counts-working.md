---
week: 2026-11-16
kind: Mergepace now
---
- **"What this repository needs" counts the agents working, not the launchers.** One launcher starts as many runs as the limits allow, so the plan now reads like "Builders: 6 working (5 strong) of 7 needed (3 strong) · 3 launchers" and no longer asks you to add launchers you don't need. It shows a gap only when the work needs a tier that none of your launchers can start, and then says what to add: "No strong builder launcher: add one on the Agents page." The same words show on the Agents page, in `repo_status`'s `agent_plan` and on Setup.

---
week: 2026-11-16
kind: Mergepace now
---
- **Agents stop as soon as their work is no longer needed.** When a run's task is closed, its pull request is merged or closed, or another session takes its claim over, its next `renew_claim` or `can_merge` answers `stop` with the reason in plain words. The built-in builder and reviewer texts then push what's done, give the claim back and end the run, so it stops spending tokens. Mergepace decides this from what it already knows, with no extra calls to GitHub. `mergepace renew` now exits 3 when the claim isn't renewed.

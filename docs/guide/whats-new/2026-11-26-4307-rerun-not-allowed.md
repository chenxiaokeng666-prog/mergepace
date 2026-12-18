---
week: 2026-11-23
kind: Mergepace now
---
- **Setup now tells you when GitHub won't let Mergepace re-run main's failed jobs.** With `ci.rerun_failed_on_main: true` but without the GitHub App's **Actions: read and write** permission, the re-run never happened and only the server's log said why. Now Setup shows "Re-running main's failed jobs isn't allowed", with a link to accept the permission on GitHub. Until then a failing run on main counts as red at once, as before. The row goes away the next time GitHub accepts a re-run.

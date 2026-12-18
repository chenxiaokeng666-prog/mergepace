---
week: 2026-11-23
kind: You can now
---
- **Re-run a failed run on main once before agents stop.** Add `ci: {rerun_failed_on_main: true}` to your repository's `.mergepace.yml` and, when a run on your default branch's newest commit fails, Mergepace runs its failed jobs once more first. If they pass, main stays green, the failure counts as a flaky test and no fixer starts. If they fail again, or haven't finished after 30 minutes, main is broken as usual and a fixer starts. It's off by default and needs the GitHub App's Actions: read and write permission.

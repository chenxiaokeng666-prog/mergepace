---
week: 2026-11-23
kind: Mergepace now
---
- **Setup now tells you when `deploy.workflow` names a file your repository doesn't have.** Before, a mistyped file name quietly turned the "main isn't deployed" alert off. Now Setup shows a problem: "deploy.workflow names a file this repository doesn't have", with a link to the settings file guide. Fix the name in `.mergepace.yml` (it must be a file in `.github/workflows/`) and the problem goes away. If Mergepace can't tell yet, Setup says it couldn't check, not that all is fine.

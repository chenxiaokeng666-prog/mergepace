---
week: 2026-11-30
kind: You can now
---
- **Run a hung check from another app again, from Today.** When a pull request waits only on a check from another app (say a website preview stuck "Building"), its row under Needs you now has **Run again**. Pressing it asks GitHub to run that app's check once more; Mergepace still waits for the check. If GitHub refuses, the row tells you to run it from the pull request's Checks tab. Only people with write access see the button. See [Troubleshooting](../troubleshooting.md#other-app-check-hung).

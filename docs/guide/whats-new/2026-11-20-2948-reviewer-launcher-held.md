---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace now stops starting reviewers whose approvals can't count, even from a launcher without `runs_as`.** When two reviewer runs in a row from such a launcher are refused because they sign in as the account your builders use, Mergepace holds that launcher instead of using up the day's starts, and the Setup page offers **Use my account for the reviewer launchers** to fix it. Pressing it, making a reviewer key, or pausing and resuming the launcher starts it again.

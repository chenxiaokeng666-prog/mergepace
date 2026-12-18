---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace now reads the Report's history again at most every 30 minutes after GitHub events, one period at a time.** On a busy repository it re-read every period's pull requests every 5 minutes, and that was the biggest user of GitHub's hourly API limit, so merges and agents waited. The Report can now be up to 30 minutes old between hourly refreshes.

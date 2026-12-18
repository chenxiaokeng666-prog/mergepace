---
week: 2026-11-23
kind: Mergepace now
---
- **Mergepace learns about your CI runs from GitHub's deliveries instead of asking for them.** Main's state, whether main is deployed, and how long jobs wait for a runner now come from the Workflow run and Workflow job events, kept for every server copy, so Mergepace makes far fewer CI calls against your GitHub API limit. Tick **Workflow job** on your GitHub App's Permissions & events page to get the full saving; without it everything works as before.

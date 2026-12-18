---
week: 2026-11-16
kind: Mergepace now
---
- **Mergepace reads your git host less often to decide who to start.** Starting agents now follows events (webhooks, claims, a run ending) and runs at once on each. The regular check that catches a missed event now runs every 10 minutes while webhooks arrive, and backs off for a quiet repository (every 30 minutes, then hourly, then every 3 hours). It stops after 7 quiet days and starts again on the next event. If webhooks stop arriving, a repository with work going on goes back to a check every minute, so nothing stalls. Nothing to set up.

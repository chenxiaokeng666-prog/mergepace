---
week: 2026-11-16
kind: Mergepace now
---
- **A deploy no longer needs a gap between deploys on a busy repository.** A new copy starts from what the database keeps, so its first 5 minutes cost the git host only a few calls more than a copy that was already running (27 more for 6 repositories with 5 tasks and 4 pull requests each, in our test). With the database on, you can leave `DEPLOY_MIN_GAP_MINUTES` unset: see [Hosting](../../hosting.md).
